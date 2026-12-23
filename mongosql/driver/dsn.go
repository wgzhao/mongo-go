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
	// field names (with _id first when present) as result columns. Fields that
	// only appear in documents after the initial sample window are silently
	// omitted; use explicit projections or StarModeJSON for evolving schemas.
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
//
// Multi-host MongoDB URIs (such as mongodb://h1:27017,h2/db?...) are supported
// without relying on net/url.Parse, and all non-driver query parameters are
// preserved verbatim in their original order and encoding.
func ParseDSN(dsn string) (*Config, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, fmt.Errorf("mongosql/driver: empty DSN")
	}

	var rest string
	var scheme string
	switch {
	case strings.HasPrefix(trimmed, "mongodb://"):
		scheme = "mongodb://"
		rest = trimmed[len(scheme):]
	case strings.HasPrefix(trimmed, "mongodb+srv://"):
		scheme = "mongodb+srv://"
		rest = trimmed[len(scheme):]
	default:
		if idx := strings.Index(trimmed, "://"); idx >= 0 {
			return nil, fmt.Errorf("mongosql/driver: unsupported URI scheme %q (expected mongodb or mongodb+srv)", trimmed[:idx])
		}
		return nil, fmt.Errorf("mongosql/driver: invalid DSN (expected mongodb:// or mongodb+srv://)")
	}

	basePart := rest
	rawQuery := ""
	hasQuery := false
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		basePart = rest[:qIdx]
		rawQuery = rest[qIdx+1:]
		hasQuery = true
	}

	authority := basePart
	dbPath := ""
	if slashIdx := strings.IndexByte(basePart, '/'); slashIdx >= 0 {
		authority = basePart[:slashIdx]
		dbPath = basePart[slashIdx+1:]
	}
	if authority == "" {
		return nil, fmt.Errorf("mongosql/driver: missing host in DSN")
	}

	dbName := dbPath
	if dbName != "" {
		if unescaped, err := url.PathUnescape(dbName); err == nil {
			dbName = unescaped
		}
	}

	cfg := &Config{
		Database:         dbName,
		StarMode:         StarModeInfer,
		SchemaSampleSize: defaultSchemaSampleSize,
	}

	var keptParams []string
	if hasQuery && rawQuery != "" {
		for _, pair := range strings.Split(rawQuery, "&") {
			if pair == "" {
				continue
			}
			rawKey, rawVal, _ := strings.Cut(pair, "=")
			key, err := url.QueryUnescape(rawKey)
			if err != nil {
				key = rawKey
			}
			val, err := url.QueryUnescape(rawVal)
			if err != nil {
				val = rawVal
			}

			switch key {
			case "database":
				if cfg.Database == "" && val != "" {
					cfg.Database = val
				}
			case "readOnly":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return nil, fmt.Errorf("mongosql/driver: invalid readOnly value %q: %w", val, err)
				}
				cfg.ReadOnly = b
			case "allowDestructive":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return nil, fmt.Errorf("mongosql/driver: invalid allowDestructive value %q: %w", val, err)
				}
				cfg.AllowDestructive = b
			case "maxRows":
				n, err := strconv.ParseInt(val, 10, 64)
				if err != nil || n < 0 {
					return nil, fmt.Errorf("mongosql/driver: invalid maxRows value %q (must be a non-negative integer)", val)
				}
				cfg.MaxRows = n
			case "starMode":
				switch StarMode(strings.ToLower(val)) {
				case StarModeInfer:
					cfg.StarMode = StarModeInfer
				case StarModeJSON:
					cfg.StarMode = StarModeJSON
				default:
					return nil, fmt.Errorf("mongosql/driver: invalid starMode %q (expected %q or %q)", val, StarModeInfer, StarModeJSON)
				}
			case "schemaSampleSize":
				n, err := strconv.Atoi(val)
				if err != nil || n < 1 {
					return nil, fmt.Errorf("mongosql/driver: invalid schemaSampleSize %q (must be >= 1)", val)
				}
				cfg.SchemaSampleSize = n
			default:
				keptParams = append(keptParams, pair)
			}
		}
	}

	if cfg.Database == "" {
		return nil, fmt.Errorf("mongosql/driver: database name is required in URI path (e.g. mongodb://host:27017/mydb) or ?database=mydb")
	}

	cleanURI := scheme + basePart
	if len(keptParams) > 0 {
		cleanURI += "?" + strings.Join(keptParams, "&")
	}
	cfg.URI = cleanURI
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
