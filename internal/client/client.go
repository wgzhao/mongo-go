package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/wgzhao/mongo-go/internal/config"
)

type ServerInfo struct {
	Version        string
	ReplicaSetName string
	Role           string // "primary", "secondary", "mongos", "direct", ""
}

type Session struct {
	mu           sync.RWMutex
	client       *mongo.Client
	currentDB    string
	timeout      time.Duration
	serverInfo   ServerInfo
	activeCancel context.CancelFunc
}

func Connect(ctx context.Context, opts *config.Options) (*Session, error) {
	if opts.NoDB {
		return &Session{
			currentDB: opts.Database,
			timeout:   opts.Timeout,
		}, nil
	}

	clientOpts := options.Client().
		ApplyURI(opts.URI).
		SetConnectTimeout(opts.ConnTimout).
		SetServerSelectionTimeout(opts.ConnTimout)

	if opts.DirectConnection != nil {
		clientOpts.SetDirect(*opts.DirectConnection)
	} else if clientOpts.Direct == nil &&
		clientOpts.ReplicaSet == nil &&
		len(clientOpts.Hosts) == 1 &&
		!strings.HasPrefix(opts.URI, "mongodb+srv://") {
		// Align with mongosh: default to directConnection=true for single-host seeds.
		clientOpts.SetDirect(true)
	}

	if opts.Username != "" {
		cred := options.Credential{
			Username:      opts.Username,
			Password:      opts.Password,
			AuthSource:    opts.AuthDB,
			AuthMechanism: opts.AuthMech,
		}
		if cred.AuthSource == "" {
			cred.AuthSource = "admin"
		}
		clientOpts.SetAuth(cred)
	}

	if opts.TLSCAFile != "" || opts.TLSCertKeyFile != "" {
		tlsCfg, err := buildTLSConfig(opts)
		if err != nil {
			return nil, fmt.Errorf("tls configuration error: %w", err)
		}
		clientOpts.SetTLSConfig(tlsCfg)
	}

	mc, err := mongo.Connect(clientOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to create MongoDB client: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, opts.ConnTimout)
	defer cancel()
	if err := mc.Ping(pingCtx, readpref.Primary()); err != nil {
		if err2 := mc.Ping(pingCtx, readpref.SecondaryPreferred()); err2 != nil {
			_ = mc.Disconnect(context.Background())
			return nil, fmt.Errorf("failed to connect to MongoDB: %w", err)
		}
	}

	s := &Session{
		client:    mc,
		currentDB: opts.Database,
		timeout:   opts.Timeout,
	}
	if s.currentDB == "" {
		s.currentDB = "test"
	}
	s.discoverServerInfo(pingCtx)
	return s, nil
}

func buildTLSConfig(opts *config.Options) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if opts.TLSCAFile != "" {
		pemBytes, err := os.ReadFile(opts.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("read tlsCAFile: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("failed to parse CA certificates from %s", opts.TLSCAFile)
		}
		cfg.RootCAs = pool
	}
	if opts.TLSCertKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(opts.TLSCertKeyFile, opts.TLSCertKeyFile)
		if err != nil {
			return nil, fmt.Errorf("load tlsCertificateKeyFile: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

func (s *Session) discoverServerInfo(ctx context.Context) {
	if s.client == nil {
		return
	}
	admin := s.client.Database("admin")

	var buildInfo struct {
		Version string `bson:"version"`
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&buildInfo); err == nil {
		s.serverInfo.Version = buildInfo.Version
	}

	var hello struct {
		IsWritablePrimary bool   `bson:"isWritablePrimary"`
		IsMaster          bool   `bson:"ismaster"`
		Secondary         bool   `bson:"secondary"`
		SetName           string `bson:"setName"`
		Msg               string `bson:"msg"`
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		_ = admin.RunCommand(ctx, bson.D{{Key: "isMaster", Value: 1}}).Decode(&hello)
	}
	s.serverInfo.ReplicaSetName = hello.SetName
	switch {
	case hello.Msg == "isdbgrid":
		s.serverInfo.Role = "mongos"
	case hello.SetName != "" && (hello.IsWritablePrimary || hello.IsMaster):
		s.serverInfo.Role = "primary"
	case hello.SetName != "" && hello.Secondary:
		s.serverInfo.Role = "secondary"
	case hello.SetName != "":
		s.serverInfo.Role = "direct"
	}
}

func (s *Session) Client() *mongo.Client                 { return s.client }
func (s *Session) Connected() bool                       { return s.client != nil }
func (s *Session) ServerInfo() ServerInfo                { return s.serverInfo }
func (s *Session) Database() *mongo.Database             { return s.client.Database(s.CurrentDB()) }
func (s *Session) SiblingDB(name string) *mongo.Database { return s.client.Database(name) }

func (s *Session) CurrentDB() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentDB
}

func (s *Session) UseDB(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentDB = name
}

func (s *Session) Timeout() time.Duration {
	if s.timeout <= 0 {
		return 30 * time.Second
	}
	return s.timeout
}

// OpContext returns a cancellable context registered as the active operation,
// allowing Ctrl+C in the REPL to abort an in-flight query without exiting.
func (s *Session) OpContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), s.Timeout())
	s.mu.Lock()
	s.activeCancel = cancel
	s.mu.Unlock()
	return ctx, func() {
		s.mu.Lock()
		s.activeCancel = nil
		s.mu.Unlock()
		cancel()
	}
}

// CancelActiveOp cancels the currently running database operation, if any.
func (s *Session) CancelActiveOp() bool {
	s.mu.RLock()
	cancel := s.activeCancel
	s.mu.RUnlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

func (s *Session) Prompt() string {
	if !s.Connected() {
		return "> "
	}
	db := s.CurrentDB()
	info := s.serverInfo
	if info.ReplicaSetName != "" {
		if info.Role != "" {
			return fmt.Sprintf("%s [%s] %s> ", info.ReplicaSetName, info.Role, db)
		}
		return fmt.Sprintf("%s %s> ", info.ReplicaSetName, db)
	}
	if info.Role == "mongos" {
		return fmt.Sprintf("[mongos] %s> ", db)
	}
	return fmt.Sprintf("%s> ", db)
}

func (s *Session) Close(ctx context.Context) error {
	if s.client == nil {
		return nil
	}
	return s.client.Disconnect(ctx)
}
