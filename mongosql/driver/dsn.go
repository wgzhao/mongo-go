package driver

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/wgzhao/mongo-go/mongosql"
)

// StarMode controls how SELECT * queries map schemaless MongoDB documents to
// SQL result columns.
type StarMode string

const (
	// StarModeInfer buffers up to SchemaSampleSize rows to discover and merge
	// field names (with _id first when present) as result columns.
	StarModeInfer StarMode = "infer"

	// StarModeJSON returns a single column named "doc" containing each document
	// serialized as relaxed Extended JSON.
	StarModeJSON StarMode = "json"
)

const defaultSchemaSampleSize = 100

// Config holds the parsed connection URI and driver options.
type Config struct {
	URI              string
	Database         string
	ReadOnly         bool
	AllowDestructive bool
	MaxRows          int64
	StarMode         StarMode
	SchemaSampleSize int
}

// ParseDSN parses a MongoDB connection URI, extracting driver-specific query
// parameters and returning a clean MongoDB URI suitable for mongo-driver/v2.
func ParseDSN(dsn string) (*Config, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("mongosql/driver: empty DSN")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("mongosql/driver: invalid DSN: %w", err)
	}
	if u.Scheme != "mongodb" && u.Scheme != "mongodb+srv" {
		return nil, fmt.Errorf("mongosql/driver: unsupported URI scheme %q (expected mongodb or mongodb+srv)", u.Scheme)
	}

	cfg := &Config{
		Database:         strings.TrimPrefix(u.Path, "/"),
		StarMode:         StarModeInfer,
		SchemaSampleSize: defaultSchemaSampleSize,
	}

	q := u.Query()
	driverKeys := []string{
		"database",
		"readOnly",
		"allowDestructive",
		"maxRows",
		"starMode",
		"schemaSampleSize",
	}

	if v := q.Get("database"); v != "" {
		if cfg.Database == "" {
			cfg.Database = v
		}
	}
	if v := q.Get("readOnly"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("mongosql/driver: invalid readOnly value %q: %w", v, err)
		}
		cfg.ReadOnly = b
	}
	if v := q.Get("allowDestructive"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("mongosql/driver: invalid allowDestructive value %q: %w", v, err)
		}
		cfg.AllowDestructive = b
	}
	if v := q.Get("maxRows"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("mongosql/driver: invalid maxRows value %q (must be a non-negative integer)", v)
		}
		cfg.MaxRows = n
	}
	if v := q.Get("starMode"); v != "" {
		switch StarMode(strings.ToLower(v)) {
		case StarModeInfer:
			cfg.StarMode = StarModeInfer
		case StarModeJSON:
			cfg.StarMode = StarModeJSON
		default:
			return nil, fmt.Errorf("mongosql/driver: invalid starMode %q (expected %q or %q)", v, StarModeInfer, StarModeJSON)
		}
	}
	if v := q.Get("schemaSampleSize"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("mongosql/driver: invalid schemaSampleSize %q (must be >= 1)", v)
		}
		cfg.SchemaSampleSize = n
	}

	if cfg.Database == "" {
		return nil, fmt.Errorf("mongosql/driver: database name is required in URI path (e.g. mongodb://host:27017/mydb) or ?database=mydb")
	}

	for _, k := range driverKeys {
		q.Del(k)
	}
	u.RawQuery = q.Encode()
	cfg.URI = u.String()
	return cfg, nil
}

func (c *Config) execOptions() []mongosql.Option {
	var opts []mongosql.Option
	if c.ReadOnly {
		opts = append(opts, mongosql.WithReadOnly(true))
	}
	if c.AllowDestructive {
		opts = append(opts, mongosql.WithAllowDestructive(true))
	}
	if c.MaxRows > 0 {
		opts = append(opts, mongosql.WithMaxRows(c.MaxRows))
	}
	return opts
}
