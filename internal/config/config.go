package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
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
	SlowQuery        time.Duration
	MaxRows          int64
	MaxRowsSet       bool

	Profile       string
	SaveProfile   string
	DeleteProfile string
	ListProfiles  bool
	ConfigFile    string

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

	fs.StringVar(&opts.Profile, "profile", "", "Load connection settings from a saved profile")
	fs.StringVar(&opts.SaveProfile, "save-profile", "", "Save current connection settings under a profile name and exit")
	fs.StringVar(&opts.DeleteProfile, "delete-profile", "", "Delete a saved connection profile and exit")
	fs.BoolVar(&opts.ListProfiles, "list-profiles", false, "List all saved connection profiles and exit")
	fs.StringVar(&opts.ConfigFile, "config", "", "Path to profiles config file (default ~/.mongo-go/profiles.json)")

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
	fs.DurationVar(&opts.ConnTimout, "connect-timeout", opts.ConnTimout, "Timeout for initial connection and server selection")
	fs.DurationVar(&opts.SlowQuery, "slow-query", 0, "Warn when a query takes at least this duration (e.g. 500ms, 1s)")
	fs.Int64Var(&opts.MaxRows, "max-rows", 0, "Default row cap for SQL SELECT without LIMIT (0 = unlimited; interactive default: 1000)")
	fs.BoolVarP(&opts.Version, "version", "v", false, "Show version information")
	fs.BoolVarP(&opts.Help, "help", "h", false, "Show help message")

	if err := fs.Parse(args); err != nil {
		return nil, fs, err
	}

	if fs.Changed("max-rows") {
		if opts.MaxRows < 0 {
			return nil, fs, fmt.Errorf("invalid --max-rows value %d: must be >= 0", opts.MaxRows)
		}
		opts.MaxRowsSet = true
	}

	if fs.Changed("directConnection") {
		opts.DirectConnection = &directFlag
	}

	if opts.Profile != "" {
		if err := opts.applySavedProfile(fs); err != nil {
			return nil, fs, err
		}
	}

	if opts.Password == "__PROMPT__" {
		opts.Password = ""
		opts.PromptPassword = true
	} else if opts.Username != "" && opts.Password == "" && !fs.Changed("password") {
		opts.PromptPassword = true
	}

	if opts.JSON != "" && opts.JSON != "relaxed" && opts.JSON != "canonical" {
		return nil, fs, fmt.Errorf("invalid --json value %q: expected 'relaxed' or 'canonical'", opts.JSON)
	}

	positional := fs.Args()
	for i, arg := range positional {
		if i == 0 && !strings.HasSuffix(arg, ".js") && !strings.HasSuffix(arg, ".sql") {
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

func (o *Options) applySavedProfile(fs *pflag.FlagSet) error {
	cfgPath, err := ResolveProfilePath(o.ConfigFile)
	if err != nil {
		return err
	}
	store, err := LoadProfileStore(cfgPath)
	if err != nil {
		return err
	}
	p, ok := store.Profiles[o.Profile]
	if !ok {
		return fmt.Errorf("profile %q not found in %s", o.Profile, cfgPath)
	}

	if p.URI != "" {
		if err := o.applyURIWithOverrides(p.URI, fs); err != nil {
			return fmt.Errorf("profile %q: %w", o.Profile, err)
		}
	}
	if p.Host != "" && !fs.Changed("host") {
		o.Host = p.Host
	}
	if p.Port > 0 && !fs.Changed("port") {
		o.Port = p.Port
	}
	if p.Database != "" {
		o.Database = p.Database
	}
	if p.Username != "" && !fs.Changed("username") {
		o.Username = p.Username
	}
	if p.Password != "" && !fs.Changed("password") {
		o.Password = p.Password
		o.PromptPassword = false
	}
	if p.AuthDB != "" && !fs.Changed("authenticationDatabase") {
		o.AuthDB = p.AuthDB
	}
	if p.AuthMech != "" && !fs.Changed("authenticationMechanism") {
		o.AuthMech = p.AuthMech
	}
	if p.DirectConnection != nil && !fs.Changed("directConnection") {
		v := *p.DirectConnection
		o.DirectConnection = &v
	}
	if p.TLS && !fs.Changed("tls") {
		o.TLS = true
	}
	if p.TLSCAFile != "" && !fs.Changed("tlsCAFile") {
		o.TLSCAFile = p.TLSCAFile
	}
	if p.TLSCertKeyFile != "" && !fs.Changed("tlsCertificateKeyFile") {
		o.TLSCertKeyFile = p.TLSCertKeyFile
	}
	if p.TLSAllowInvalidCerts && !fs.Changed("tlsAllowInvalidCertificates") {
		o.TLSAllowInvalidCerts = true
	}
	if p.TLSAllowInvalidHostnames && !fs.Changed("tlsAllowInvalidHostnames") {
		o.TLSAllowInvalidHostnames = true
	}
	if p.Timeout != "" && !fs.Changed("timeout") {
		d, err := time.ParseDuration(p.Timeout)
		if err != nil {
			return fmt.Errorf("profile %q invalid timeout %q: %w", o.Profile, p.Timeout, err)
		}
		o.Timeout = d
	}
	if p.ConnectTimeout != "" && !fs.Changed("connect-timeout") {
		d, err := time.ParseDuration(p.ConnectTimeout)
		if err != nil {
			return fmt.Errorf("profile %q invalid connect_timeout %q: %w", o.Profile, p.ConnectTimeout, err)
		}
		o.ConnTimout = d
	}
	if p.SlowQuery != "" && !fs.Changed("slow-query") {
		d, err := time.ParseDuration(p.SlowQuery)
		if err != nil {
			return fmt.Errorf("profile %q invalid slow_query %q: %w", o.Profile, p.SlowQuery, err)
		}
		o.SlowQuery = d
	}

	// If credentials will be passed via Options (e.g. saved username without password,
	// --username override, or interactive --password prompt), preserve the profile URI's
	// effective authSource/authMechanism so client.Connect does not default to "admin".
	if p.URI != "" && o.Username != "" {
		if u, uerr := url.Parse(o.URI); uerr == nil {
			if o.AuthDB == "" {
				if src := u.Query().Get("authSource"); src != "" {
					o.AuthDB = src
				} else if db := strings.TrimPrefix(u.Path, "/"); db != "" {
					o.AuthDB = db
				} else {
					o.AuthDB = "admin"
				}
			}
			if o.AuthMech == "" {
				if mech := u.Query().Get("authMechanism"); mech != "" {
					o.AuthMech = mech
				}
			}
		}
	}
	return nil
}

// applyURIWithOverrides loads a saved URI and merges any explicit CLI flag overrides
// (--host, --port, -u, -p, --authenticationDatabase, --authenticationMechanism, --tls*)
// while keeping o.URI authoritative for URI credentials, implied authSource, and query options.
func (o *Options) applyURIWithOverrides(rawURI string, fs *pflag.FlagSet) error {
	u, err := url.Parse(rawURI)
	if err != nil {
		return fmt.Errorf("invalid connection URI %q: %w", rawURI, err)
	}

	if db := strings.TrimPrefix(u.Path, "/"); db != "" {
		o.Database = db
	}

	q := u.Query()
	mutated := false
	isMultiHost := strings.Contains(u.Host, ",")

	if fs.Changed("host") || fs.Changed("port") {
		mutated = true
		if fs.Changed("port") {
			// mongodb+srv URIs do not allow explicit port numbers.
			if u.Scheme == "mongodb+srv" {
				u.Scheme = "mongodb"
			}
			if fs.Changed("host") {
				u.Host = net.JoinHostPort(o.Host, strconv.Itoa(o.Port))
			} else if isMultiHost {
				u.Host = replaceSeedPorts(u.Host, o.Port)
			} else {
				host := o.Host
				if h := u.Hostname(); h != "" {
					host = h
				}
				u.Host = net.JoinHostPort(host, strconv.Itoa(o.Port))
			}
		} else {
			// Only --host changed.
			if u.Scheme == "mongodb+srv" {
				u.Host = o.Host
			} else if isMultiHost {
				u.Host = net.JoinHostPort(o.Host, strconv.Itoa(o.Port))
			} else {
				port := u.Port()
				if port == "" {
					port = strconv.Itoa(o.Port)
				}
				u.Host = net.JoinHostPort(o.Host, port)
			}
		}
	}

	if fs.Changed("username") || fs.Changed("password") {
		mutated = true
		user := o.Username
		if !fs.Changed("username") && u.User != nil {
			user = u.User.Username()
		}
		if user != "" {
			if fs.Changed("password") && o.Password != "__PROMPT__" {
				u.User = url.UserPassword(user, o.Password)
				// Credentials are merged into o.URI; clear Options fields so client.Connect
				// relies on ApplyURI and preserves the URI's effective authSource.
				o.Username = ""
				o.Password = ""
			} else {
				u.User = url.User(user)
				o.Username = user
			}
		}
	}

	if fs.Changed("authenticationDatabase") {
		mutated = true
		q.Set("authSource", o.AuthDB)
	}
	if fs.Changed("authenticationMechanism") {
		mutated = true
		q.Set("authMechanism", o.AuthMech)
	}
	if fs.Changed("tls") {
		mutated = true
		q.Set("tls", strconv.FormatBool(o.TLS))
	}
	if fs.Changed("tlsAllowInvalidCertificates") {
		mutated = true
		q.Set("tlsAllowInvalidCertificates", strconv.FormatBool(o.TLSAllowInvalidCerts))
	}
	if fs.Changed("tlsAllowInvalidHostnames") {
		mutated = true
		q.Set("tlsAllowInvalidHostnames", strconv.FormatBool(o.TLSAllowInvalidHostnames))
	}

	if mutated {
		u.RawQuery = q.Encode()
		o.URI = u.String()
	} else {
		o.URI = rawURI
	}
	return nil
}

func replaceSeedPorts(hostList string, port int) string {
	portStr := strconv.Itoa(port)
	seeds := strings.Split(hostList, ",")
	out := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		seed = strings.TrimSpace(seed)
		if seed == "" {
			continue
		}
		host := seed
		if h, _, err := net.SplitHostPort(seed); err == nil {
			host = h
		} else {
			host = strings.TrimSuffix(strings.TrimPrefix(seed, "["), "]")
		}
		out = append(out, net.JoinHostPort(host, portStr))
	}
	return strings.Join(out, ",")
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
	return RedactURI(o.URI)
}
