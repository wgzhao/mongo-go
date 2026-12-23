package driver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	isql "github.com/wgzhao/mongo-go/internal/sql"
	"github.com/wgzhao/mongo-go/mongosql"
)

// DriverName is the name registered with database/sql.
const DriverName = "mongogo"

var (
	// ErrTransactionsNotSupported is returned when Begin / BeginTx is called.
	ErrTransactionsNotSupported = errors.New("mongosql/driver: SQL transactions are not supported")

	// ErrLastInsertIDNotSupported is returned by Result.LastInsertId when the
	// inserted document ID is not an integer (e.g., bson.ObjectID or string).
	ErrLastInsertIDNotSupported = errors.New("mongosql/driver: LastInsertId is not supported for non-integer MongoDB _id values")
)

func init() {
	sql.Register(DriverName, &Driver{})
}

// Driver implements database/sql/driver.Driver and driver.DriverContext.
type Driver struct{}

// Open opens a standalone connection using the provided MongoDB DSN.
// Closing the returned connection disconnects its underlying *mongo.Client.
func (d *Driver) Open(dsn string) (driver.Conn, error) {
	connector, err := d.openConnector(dsn)
	if err != nil {
		return nil, err
	}
	c, err := connector.Connect(context.Background())
	if err != nil {
		_ = connector.Close()
		return nil, err
	}
	mc := c.(*conn)
	mc.closeHook = connector.Close
	return mc, nil
}

// OpenConnector parses dsn and creates a Connector backed by a shared *mongo.Client.
func (d *Driver) OpenConnector(dsn string) (driver.Connector, error) {
	return d.openConnector(dsn)
}

func (d *Driver) openConnector(dsn string) (*Connector, error) {
	cfg, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	client, err := mongo.Connect(options.Client().ApplyURI(cfg.URI))
	if err != nil {
		return nil, fmt.Errorf("mongosql/driver: connect failed: %w", err)
	}
	db := client.Database(cfg.Database)
	return &Connector{
		driver:           d,
		client:           client,
		ownsClient:       true,
		exec:             mongosql.New(db, cfg.execOptions()...),
		starMode:         cfg.StarMode,
		schemaSampleSize: cfg.SchemaSampleSize,
	}, nil
}

// ConnectorOption configures a Connector created via NewConnector or OpenDB.
type ConnectorOption func(*connectorConfig)

type connectorConfig struct {
	execOpts         []mongosql.Option
	starMode         StarMode
	schemaSampleSize int
}

// WithReadOnly rejects DML write statements with mongosql.ErrReadOnly.
func WithReadOnly(v bool) ConnectorOption {
	return func(c *connectorConfig) { c.execOpts = append(c.execOpts, mongosql.WithReadOnly(v)) }
}

// WithAllowDestructive controls whether unguarded UPDATE/DELETE statements are allowed.
func WithAllowDestructive(v bool) ConnectorOption {
	return func(c *connectorConfig) { c.execOpts = append(c.execOpts, mongosql.WithAllowDestructive(v)) }
}

// WithMaxRows caps the number of rows returned for SELECT queries without LIMIT.
func WithMaxRows(n int64) ConnectorOption {
	return func(c *connectorConfig) { c.execOpts = append(c.execOpts, mongosql.WithMaxRows(n)) }
}

// WithStarMode configures how SELECT * maps documents to SQL columns.
func WithStarMode(mode StarMode) ConnectorOption {
	return func(c *connectorConfig) { c.starMode = mode }
}

// WithSchemaSampleSize sets the number of rows buffered to infer SELECT * columns.
func WithSchemaSampleSize(n int) ConnectorOption {
	return func(c *connectorConfig) { c.schemaSampleSize = n }
}

// NewConnector wraps an existing *mongo.Database in a database/sql/driver.Connector.
// Closing the returned Connector or *sql.DB does NOT disconnect the caller's *mongo.Client.
func NewConnector(db *mongo.Database, opts ...ConnectorOption) *Connector {
	cfg := connectorConfig{
		starMode:         StarModeInfer,
		schemaSampleSize: defaultSchemaSampleSize,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	var client *mongo.Client
	if db != nil {
		client = db.Client()
	}
	return &Connector{
		driver:           &Driver{},
		client:           client,
		ownsClient:       false,
		exec:             mongosql.New(db, cfg.execOpts...),
		starMode:         cfg.starMode,
		schemaSampleSize: cfg.schemaSampleSize,
	}
}

// OpenDB is a convenience helper that wraps an existing *mongo.Database into a *sql.DB.
func OpenDB(db *mongo.Database, opts ...ConnectorOption) *sql.DB {
	return sql.OpenDB(NewConnector(db, opts...))
}

// Connector implements database/sql/driver.Connector and io.Closer.
type Connector struct {
	driver           driver.Driver
	client           *mongo.Client
	ownsClient       bool
	exec             *mongosql.Executor
	starMode         StarMode
	schemaSampleSize int

	closeOnce sync.Once
	closeErr  error
}

// Connect returns a lightweight connection sharing the Connector's *mongo.Client pool.
func (c *Connector) Connect(ctx context.Context) (driver.Conn, error) {
	if c == nil || c.exec == nil || c.exec.Database() == nil {
		return nil, mongosql.ErrNilDatabase
	}
	return &conn{
		exec:             c.exec,
		starMode:         c.starMode,
		schemaSampleSize: c.schemaSampleSize,
	}, nil
}

// Driver returns the underlying Driver.
func (c *Connector) Driver() driver.Driver {
	return c.driver
}

// Close disconnects the underlying *mongo.Client if it was created by OpenConnector.
func (c *Connector) Close() error {
	c.closeOnce.Do(func() {
		if c.ownsClient && c.client != nil {
			c.closeErr = c.client.Disconnect(context.Background())
		}
	})
	return c.closeErr
}

type conn struct {
	exec             *mongosql.Executor
	starMode         StarMode
	schemaSampleSize int
	closeHook        func() error
	closed           bool
}

var (
	_ driver.Conn               = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
	_ driver.Validator          = (*conn)(nil)
)

func (c *conn) CheckNamedValue(nv *driver.NamedValue) error {
	return checkNamedValue(nv)
}

func (c *conn) Ping(ctx context.Context) error {
	if c.closed {
		return driver.ErrBadConn
	}
	db := c.exec.Database()
	if db == nil || db.Client() == nil {
		return mongosql.ErrNilDatabase
	}
	return db.Client().Ping(ctx, nil)
}

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *conn) PrepareContext(_ context.Context, query string) (driver.Stmt, error) {
	if c.closed {
		return nil, driver.ErrBadConn
	}
	numInput, err := mongosql.CountParams(query)
	if err != nil {
		return nil, err
	}
	return &stmt{
		conn:     c,
		query:    query,
		numInput: numInput,
	}, nil
}

func (c *conn) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	if c.closeHook != nil {
		return c.closeHook()
	}
	return nil
}

func (c *conn) Begin() (driver.Tx, error) {
	return nil, ErrTransactionsNotSupported
}

func (c *conn) ResetSession(_ context.Context) error {
	if c.closed {
		return driver.ErrBadConn
	}
	return nil
}

func (c *conn) IsValid() bool {
	return !c.closed
}

func (c *conn) QueryContext(ctx context.Context, query string, namedArgs []driver.NamedValue) (driver.Rows, error) {
	if c.closed {
		return nil, driver.ErrBadConn
	}
	args, err := namedValuesToArgs(namedArgs)
	if err != nil {
		return nil, err
	}
	cur, err := c.exec.OpenCursor(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return newRows(ctx, cur, c.starMode, c.schemaSampleSize)
}

func (c *conn) ExecContext(ctx context.Context, query string, namedArgs []driver.NamedValue) (driver.Result, error) {
	if c.closed {
		return nil, driver.ErrBadConn
	}
	args, err := namedValuesToArgs(namedArgs)
	if err != nil {
		return nil, err
	}
	plan, err := mongosql.Compile(query, args...)
	if err != nil {
		return nil, err
	}
	res, err := c.exec.ExecPlan(ctx, plan)
	if err != nil {
		return nil, err
	}
	return &execResult{kind: plan.Kind, res: res}, nil
}

type stmt struct {
	conn     *conn
	query    string
	numInput int
	closed   bool
}

var (
	_ driver.Stmt              = (*stmt)(nil)
	_ driver.StmtExecContext   = (*stmt)(nil)
	_ driver.StmtQueryContext  = (*stmt)(nil)
	_ driver.NamedValueChecker = (*stmt)(nil)
)

func (s *stmt) CheckNamedValue(nv *driver.NamedValue) error {
	return checkNamedValue(nv)
}

func (s *stmt) Close() error {
	s.closed = true
	return nil
}

func (s *stmt) NumInput() int {
	return s.numInput
}

func (s *stmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), valuesToNamed(args))
}

func (s *stmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), valuesToNamed(args))
}

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if s.closed {
		return nil, driver.ErrBadConn
	}
	return s.conn.ExecContext(ctx, s.query, args)
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if s.closed {
		return nil, driver.ErrBadConn
	}
	return s.conn.QueryContext(ctx, s.query, args)
}

type execResult struct {
	kind mongosql.PlanKind
	res  *mongosql.ExecResult
}

func (r *execResult) LastInsertId() (int64, error) {
	if r.res == nil || len(r.res.InsertedIDs) == 0 {
		return 0, ErrLastInsertIDNotSupported
	}
	last := r.res.InsertedIDs[len(r.res.InsertedIDs)-1]
	switch id := last.(type) {
	case int64:
		return id, nil
	case int32:
		return int64(id), nil
	case int:
		return int64(id), nil
	default:
		return 0, ErrLastInsertIDNotSupported
	}
}

func (r *execResult) RowsAffected() (int64, error) {
	if r.res == nil {
		return 0, nil
	}
	switch r.kind {
	case mongosql.PlanInsert:
		return int64(len(r.res.InsertedIDs)), nil
	case mongosql.PlanDelete:
		return r.res.DeletedCount, nil
	case mongosql.PlanUpdate, mongosql.PlanUpsert:
		return r.res.ModifiedCount + r.res.UpsertedCount, nil
	default:
		return 0, nil
	}
}

func checkNamedValue(nv *driver.NamedValue) error {
	if nv.Name != "" {
		return fmt.Errorf("mongosql/driver: named parameter %q is not supported; use positional '?' or '$1' placeholders", nv.Name)
	}
	if v, err := isql.NormalizeParamValue(nv.Value); err == nil {
		nv.Value = v
		return nil
	}
	converted, err := driver.DefaultParameterConverter.ConvertValue(nv.Value)
	if err != nil {
		return fmt.Errorf("mongosql/driver: %w", err)
	}
	v, err := isql.NormalizeParamValue(converted)
	if err != nil {
		return fmt.Errorf("mongosql/driver: %w", err)
	}
	nv.Value = v
	return nil
}

func namedValuesToArgs(named []driver.NamedValue) ([]any, error) {
	if len(named) == 0 {
		return nil, nil
	}
	args := make([]any, len(named))
	for i, nv := range named {
		if nv.Name != "" {
			return nil, fmt.Errorf("mongosql/driver: named parameter %q is not supported; use positional '?' or '$1' placeholders", nv.Name)
		}
		args[i] = nv.Value
	}
	return args, nil
}

func valuesToNamed(vals []driver.Value) []driver.NamedValue {
	if len(vals) == 0 {
		return nil
	}
	out := make([]driver.NamedValue, len(vals))
	for i, v := range vals {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out
}
