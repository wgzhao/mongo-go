package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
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

// ConnectionInfo holds display-safe metadata for the active connection.
// RedactedURI and passwords are always safe to print: the password is never
// stored here in plaintext.
type ConnectionInfo struct {
	Scheme      string
	Host        string
	Username    string
	HasPassword bool
	RedactedURI string
}

type Session struct {
	mu              sync.RWMutex
	client          *mongo.Client
	currentDB       string
	timeout         time.Duration
	serverInfo      ServerInfo
	activeCancels   map[uint64]context.CancelFunc
	nextCancelID    uint64
	generation      uint64
	catalogRevision uint64
	info            ConnectionInfo
}

// NewSession wraps an existing driver client using the parsed options for the
// current database, timeout, and redacted connection summary. It is used for
// runtime reconnects and tests; it does not ping the server.
func NewSession(mc *mongo.Client, opts *config.Options) *Session {
	if opts == nil {
		opts = &config.Options{}
	}
	s := &Session{
		client:          mc,
		currentDB:       opts.Database,
		timeout:         opts.Timeout,
		generation:      1,
		catalogRevision: 1,
		info:            buildConnectionInfo(opts),
	}
	if s.currentDB == "" {
		s.currentDB = "test"
	}
	if opts.NoDB {
		s.client = nil
		s.info = ConnectionInfo{}
	}
	return s
}

func buildConnectionInfo(opts *config.Options) ConnectionInfo {
	if opts == nil || opts.URI == "" {
		return ConnectionInfo{}
	}
	info := ConnectionInfo{
		RedactedURI: config.RedactURI(opts.URI),
		HasPassword: opts.Password != "" || config.URIHasPassword(opts.URI),
		Username:    opts.Username,
	}
	u, err := url.Parse(opts.URI)
	if err != nil {
		return info
	}
	info.Scheme = u.Scheme
	info.Host = u.Host
	if info.Username == "" {
		info.Username = config.URIUsername(opts.URI)
	}
	if info.Scheme == "mongodb" && info.Host != "" && !strings.Contains(info.Host, ",") && u.Port() == "" {
		info.Host = net.JoinHostPort(u.Hostname(), "27017")
	}
	return info
}

func Connect(ctx context.Context, opts *config.Options) (*Session, error) {
	if opts.NoDB {
		return &Session{
			currentDB:       opts.Database,
			timeout:         opts.Timeout,
			generation:      1,
			catalogRevision: 1,
		}, nil
	}

	clientOpts, err := buildClientOptions(opts)
	if err != nil {
		return nil, redactConnectError(err)
	}

	mc, err := mongo.Connect(clientOpts)
	if err != nil {
		return nil, redactConnectError(fmt.Errorf("failed to create MongoDB client: %w", err))
	}

	pingCtx, cancel := context.WithTimeout(ctx, opts.ConnTimeout)
	defer cancel()
	if err := mc.Ping(pingCtx, readpref.Primary()); err != nil {
		if err2 := mc.Ping(pingCtx, readpref.SecondaryPreferred()); err2 != nil {
			_ = mc.Disconnect(context.Background())
			return nil, formatConnectError(fmt.Errorf("failed to connect to MongoDB: %w", err))
		}
	}

	s := NewSession(mc, opts)
	s.discoverServerInfo(pingCtx)
	return s, nil
}

func buildClientOptions(opts *config.Options) (*options.ClientOptions, error) {
	clientOpts := options.Client().
		ApplyURI(opts.URI).
		SetConnectTimeout(opts.ConnTimeout).
		SetServerSelectionTimeout(opts.ConnTimeout)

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
			PasswordSet:   opts.Password != "",
			AuthSource:    opts.AuthDB,
			AuthMechanism: opts.AuthMech,
		}
		if cred.AuthSource == "" {
			cred.AuthSource = "admin"
		}
		clientOpts.SetAuth(cred)
	}

	uriAllowCerts, uriAllowHostnames := parseURITLSFlags(opts.URI)
	needsTLS := clientOpts.TLSConfig != nil ||
		opts.TLS ||
		opts.TLSCAFile != "" ||
		opts.TLSCertKeyFile != "" ||
		opts.TLSAllowInvalidCerts ||
		opts.TLSAllowInvalidHostnames
	if needsTLS {
		tlsCfg, err := buildTLSConfig(clientOpts.TLSConfig, opts, uriAllowCerts, uriAllowHostnames)
		if err != nil {
			return nil, fmt.Errorf("tls configuration error: %w", err)
		}
		clientOpts.SetTLSConfig(tlsCfg)
	}

	return clientOpts, nil
}

func parseURITLSFlags(rawURI string) (allowInvalidCerts, allowInvalidHostnames bool) {
	u, err := url.Parse(rawURI)
	if err != nil {
		return false, false
	}
	for k, vals := range u.Query() {
		if len(vals) == 0 {
			continue
		}
		last := strings.ToLower(vals[len(vals)-1])
		switch strings.ToLower(k) {
		case "tlsallowinvalidcertificates":
			allowInvalidCerts = last == "true"
		case "tlsallowinvalidhostnames":
			allowInvalidHostnames = last == "true"
		}
	}
	return allowInvalidCerts, allowInvalidHostnames
}

func buildTLSConfig(base *tls.Config, opts *config.Options, uriAllowInvalidCerts, uriAllowInvalidHostnames bool) (*tls.Config, error) {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{}
	}
	if cfg.MinVersion == 0 {
		cfg.MinVersion = tls.VersionTLS12
	}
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

	allowInvalidCerts := cfg.InsecureSkipVerify || opts.TLSAllowInvalidCerts || uriAllowInvalidCerts
	allowInvalidHostnames := opts.TLSAllowInvalidHostnames || uriAllowInvalidHostnames
	if allowInvalidCerts {
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = nil
	} else if allowInvalidHostnames {
		// Validate the certificate chain against RootCAs (or system roots) while
		// omitting DNSName so mismatched hostnames are permitted.
		rootCAs := cfg.RootCAs
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("no peer certificates presented")
			}
			intermediates := x509.NewCertPool()
			for _, cert := range cs.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots:         rootCAs,
				Intermediates: intermediates,
			})
			return err
		}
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

func (s *Session) Client() *mongo.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.client
}

func (s *Session) Connected() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.client != nil
}

func (s *Session) ServerInfo() ServerInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serverInfo
}

func (s *Session) ConnectionInfo() ConnectionInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.info
}

func (s *Session) Generation() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.generation
}

// CatalogRevision increments whenever the set of catalog metadata relevant to
// completion/listing may change (a successful use or \connect). Failed
// connects leave it untouched so cached metadata remains valid.
func (s *Session) CatalogRevision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalogRevision
}

// Adopt atomically replaces this session's live connection, current database,
// server info, timeout, and display metadata with next's state. It increments
// this session's generation (invalidating old handles/cursors) and returns the
// previous driver client so the caller can disconnect it after closing cursors.
// The source session is emptied so it cannot disconnect the adopted client.
func (s *Session) Adopt(next *Session) *mongo.Client {
	if next == nil || next == s {
		return nil
	}
	next.mu.Lock()
	nc := next.client
	ndb := next.currentDB
	ntimeout := next.timeout
	ninfo := next.serverInfo
	nconn := next.info
	next.client = nil
	next.mu.Unlock()

	s.mu.Lock()
	old := s.client
	s.client = nc
	s.currentDB = ndb
	s.timeout = ntimeout
	s.serverInfo = ninfo
	s.info = nconn
	if s.currentDB == "" {
		s.currentDB = "test"
	}
	s.generation++
	if s.generation == 0 {
		s.generation = 1
	}
	s.catalogRevision++
	if s.catalogRevision == 0 {
		s.catalogRevision = 1
	}
	s.mu.Unlock()
	return old
}

func (s *Session) Database() *mongo.Database {
	s.mu.RLock()
	mc := s.client
	db := s.currentDB
	s.mu.RUnlock()
	if mc == nil {
		return nil
	}
	return mc.Database(db)
}

func (s *Session) SiblingDB(name string) *mongo.Database {
	s.mu.RLock()
	mc := s.client
	s.mu.RUnlock()
	if mc == nil {
		return nil
	}
	return mc.Database(name)
}

func (s *Session) CurrentDB() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentDB
}

func (s *Session) UseDB(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentDB = name
	s.catalogRevision++
	if s.catalogRevision == 0 {
		s.catalogRevision = 1
	}
}

func (s *Session) Timeout() time.Duration {
	s.mu.RLock()
	timeout := s.timeout
	s.mu.RUnlock()
	if timeout <= 0 {
		return 30 * time.Second
	}
	return timeout
}

// OpContext returns a cancellable context registered as an active operation,
// allowing Ctrl+C in the REPL to abort an in-flight query without exiting.
func (s *Session) OpContext() (context.Context, context.CancelFunc) {
	return s.OpContextWithTimeout(s.Timeout())
}

// OpContextWithTimeout returns a cancellable context with the requested timeout
// (falling back to s.Timeout() when timeout <= 0) registered as an active
// operation so Ctrl+C can cancel it even with custom maxTimeMS timeouts or nested calls.
func (s *Session) OpContextWithTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = s.Timeout()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	s.mu.Lock()
	s.nextCancelID++
	id := s.nextCancelID
	if s.activeCancels == nil {
		s.activeCancels = make(map[uint64]context.CancelFunc)
	}
	s.activeCancels[id] = cancel
	s.mu.Unlock()
	return ctx, func() {
		s.mu.Lock()
		delete(s.activeCancels, id)
		s.mu.Unlock()
		cancel()
	}
}

// CancelActiveOp cancels all currently running database operations, if any.
func (s *Session) CancelActiveOp() bool {
	s.mu.RLock()
	if len(s.activeCancels) == 0 {
		s.mu.RUnlock()
		return false
	}
	cancels := make([]context.CancelFunc, 0, len(s.activeCancels))
	for _, cancel := range s.activeCancels {
		cancels = append(cancels, cancel)
	}
	s.mu.RUnlock()
	for _, cancel := range cancels {
		cancel()
	}
	return true
}

func (s *Session) Prompt() string {
	s.mu.RLock()
	connected := s.client != nil
	db := s.currentDB
	info := s.serverInfo
	s.mu.RUnlock()
	if !connected {
		return "> "
	}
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
	s.mu.RLock()
	mc := s.client
	s.mu.RUnlock()
	if mc == nil {
		return nil
	}
	return mc.Disconnect(ctx)
}

var wireVersionRe = regexp.MustCompile(`reports wire version (\d+)`)

func wireVersionToMongoDB(v int) string {
	switch {
	case v <= 2:
		return "MongoDB 2.6 or older"
	case v == 3:
		return "MongoDB 3.0"
	case v == 4:
		return "MongoDB 3.2"
	case v == 5:
		return "MongoDB 3.4"
	case v == 6:
		return "MongoDB 3.6"
	default:
		return ""
	}
}

func formatConnectError(err error) error {
	err = redactConnectError(err)
	if err == nil {
		return nil
	}
	msg := err.Error()
	if m := wireVersionRe.FindStringSubmatch(msg); len(m) == 2 {
		if v, convErr := strconv.Atoi(m[1]); convErr == nil && v < 7 {
			if label := wireVersionToMongoDB(v); label != "" {
				return fmt.Errorf("%s\nhint: wire version %d corresponds to %s; mongo-go (like official mongosh and mongo-driver/v2) requires MongoDB 4.0+ (wire version >= 7). For older servers, use the legacy mongo shell.", msg, v, label)
			}
		}
	}
	return err
}

func redactConnectError(err error) error {
	if err == nil {
		return nil
	}
	msg := config.RedactText(err.Error())
	if msg == err.Error() {
		return err
	}
	return fmt.Errorf("%s", msg)
}
