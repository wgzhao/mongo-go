package config

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// Options holds CLI configuration compatible with mongosh / mongo.
type Options struct {
	URI              string
	Host             string
	Port             int
	Database         string
	Username         string
	Password         string
	PromptPassword   bool
	AuthDB           string
	AuthMech         string
	DirectConnection *bool
	NoDB             bool
	Timeout          time.Duration
	ConnTimout       time.Duration

	TLS                      bool
	TLSCAFile                string
	TLSCertKeyFile           string
	TLSAllowInvalidCerts     bool
	TLSAllowInvalidHostnames bool

	Eval    []string
	Files   []string
	Quiet   bool
	JSON    string // "", "relaxed", "canonical"
	NoColor bool
	Version bool
	Help    bool
}

// Parse parses command-line arguments in mongosh-compatible style.
func Parse(args []string) (*Options, *pflag.FlagSet, error) {
	opts := &Options{
		Host:       "localhost",
		Port:       27017,
		Database:   "test",
		Timeout:    30 * time.Second,
		ConnTimout: 10 * time.Second,
	}

	var directFlag bool

	fs := pflag.NewFlagSet("mongo-go", pflag.ContinueOnError)
	fs.SortFlags = false

	fs.StringVar(&opts.Host, "host", opts.Host, "Server to connect to")
	fs.IntVar(&opts.Port, "port", opts.Port, "Port to connect to")
	fs.StringVarP(&opts.Username, "username", "u", "", "Username for authentication")
	fs.StringVarP(&opts.Password, "password", "p", "", "Password for authentication (omit value to prompt)")
	fs.Lookup("password").NoOptDefVal = "__PROMPT__"
	fs.StringVar(&opts.AuthDB, "authenticationDatabase", "", "User source database for authentication")
	fs.StringVar(&opts.AuthMech, "authenticationMechanism", "", "Authentication mechanism (SCRAM-SHA-256, SCRAM-SHA-1, X509, etc.)")
	fs.BoolVar(&directFlag, "directConnection", false, "Force direct connection to a single host")

	fs.BoolVar(&opts.TLS, "tls", false, "Use TLS for all connections")
	fs.StringVar(&opts.TLSCAFile, "tlsCAFile", "", "Certificate Authority file for TLS")
	fs.StringVar(&opts.TLSCertKeyFile, "tlsCertificateKeyFile", "", "PEM certificate/key file for TLS")
	fs.BoolVar(&opts.TLSAllowInvalidCerts, "tlsAllowInvalidCertificates", false, "Bypass validation for server certificates")
	fs.BoolVar(&opts.TLSAllowInvalidHostnames, "tlsAllowInvalidHostnames", false, "Bypass validation for server hostnames")

	fs.StringArrayVar(&opts.Eval, "eval", nil, "Evaluate JavaScript expression(s) and exit")
	fs.StringArrayVarP(&opts.Files, "file", "f", nil, "JavaScript file(s) to execute")
	fs.BoolVar(&opts.Quiet, "quiet", false, "Silence startup banner and non-essential output")
	fs.BoolVar(&opts.NoDB, "nodb", false, "Start shell without connecting to a database")
	fs.StringVar(&opts.JSON, "json", "", "Format output as Extended JSON (relaxed or canonical)")
	fs.Lookup("json").NoOptDefVal = "relaxed"
	fs.BoolVar(&opts.NoColor, "no-color", false, "Disable ANSI color output")
	fs.DurationVar(&opts.Timeout, "timeout", opts.Timeout, "Default timeout per database operation")
	fs.BoolVarP(&opts.Version, "version", "v", false, "Show version information")
	fs.BoolVarP(&opts.Help, "help", "h", false, "Show help message")

	if err := fs.Parse(args); err != nil {
		return nil, fs, err
	}

	if fs.Changed("directConnection") {
		opts.DirectConnection = &directFlag
	}

	if opts.Password == "__PROMPT__" {
		opts.Password = ""
		opts.PromptPassword = true
	} else if opts.Username != "" && !fs.Changed("password") {
		opts.PromptPassword = true
	}

	if opts.JSON != "" && opts.JSON != "relaxed" && opts.JSON != "canonical" {
		return nil, fs, fmt.Errorf("invalid --json value %q: expected 'relaxed' or 'canonical'", opts.JSON)
	}

	positional := fs.Args()
	for i, arg := range positional {
		if i == 0 && !strings.HasSuffix(arg, ".js") {
			if err := opts.applyPositionalTarget(arg); err != nil {
				return nil, fs, err
			}
			continue
		}
		opts.Files = append(opts.Files, arg)
	}

	if !opts.NoDB && opts.URI == "" {
		opts.URI = opts.buildURI()
	}

	return opts, fs, nil
}

func (o *Options) applyPositionalTarget(target string) error {
	if strings.HasPrefix(target, "mongodb://") || strings.HasPrefix(target, "mongodb+srv://") {
		u, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("invalid connection URI %q: %w", target, err)
		}
		o.URI = target
		if u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				o.PromptPassword = false
			}
		}
		db := strings.TrimPrefix(u.Path, "/")
		if db != "" {
			o.Database = db
		}
		return nil
	}

	if strings.Contains(target, "/") {
		parts := strings.SplitN(target, "/", 2)
		hostPort := parts[0]
		if parts[1] != "" {
			o.Database = parts[1]
		}
		if strings.Contains(hostPort, ":") {
			hp := strings.SplitN(hostPort, ":", 2)
			o.Host = hp[0]
			var p int
			if _, err := fmt.Sscanf(hp[1], "%d", &p); err == nil && p > 0 {
				o.Port = p
			}
		} else if hostPort != "" {
			o.Host = hostPort
		}
		return nil
	}

	if strings.Contains(target, ":") {
		hp := strings.SplitN(target, ":", 2)
		o.Host = hp[0]
		var p int
		if _, err := fmt.Sscanf(hp[1], "%d", &p); err == nil && p > 0 {
			o.Port = p
		}
		return nil
	}

	o.Database = target
	return nil
}

func (o *Options) buildURI() string {
	u := &url.URL{
		Scheme: "mongodb",
		Host:   fmt.Sprintf("%s:%d", o.Host, o.Port),
		Path:   "/" + o.Database,
	}
	if o.Username != "" {
		if o.Password != "" {
			u.User = url.UserPassword(o.Username, o.Password)
		} else {
			u.User = url.User(o.Username)
		}
	}
	q := u.Query()
	if o.AuthDB != "" {
		q.Set("authSource", o.AuthDB)
	}
	if o.AuthMech != "" {
		q.Set("authMechanism", o.AuthMech)
	}
	if o.TLS {
		q.Set("tls", "true")
	}
	if o.TLSAllowInvalidCerts {
		q.Set("tlsAllowInvalidCertificates", "true")
	}
	if o.TLSAllowInvalidHostnames {
		q.Set("tlsAllowInvalidHostnames", "true")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// RedactedURI returns the connection URI with password masked for safe display.
func (o *Options) RedactedURI() string {
	if o.URI == "" {
		return ""
	}
	u, err := url.Parse(o.URI)
	if err != nil {
		return o.URI
	}
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			encodedUser := url.User(u.User.Username()).String()
			u.User = nil
			return strings.Replace(u.String(), "://", "://"+encodedUser+":****@", 1)
		}
	}
	return u.String()
}
