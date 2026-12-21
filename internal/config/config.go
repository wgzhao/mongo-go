package config

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// Options holds CLI configuration compatible with mongosh / mongo.
type Options struct {
	URI            string
	Host           string
	Port           int
	Database       string
	Username       string
	Password       string
	PromptPassword bool
	// PasswordPromptExplicit is true when the user passed a bare -p/--password
	// that explicitly requests an interactive prompt (priority 2).
	PasswordPromptExplicit bool
	// PasswordExplicit is true when the user supplied an explicit password value
	// via -p <value> / --password=<value> (priority 1).
	PasswordExplicit bool
	// PasswordFromProfile is true when a legacy profile supplied a stored
	// plaintext password (kept for backward compatibility).
	PasswordFromProfile bool
	// SecurityWarnings collects one-time warnings emitted to stderr by the CLI
	// (for example when a legacy profile contains a plaintext password).
	SecurityWarnings []string
	AuthDB           string
	AuthMech         string
	DirectConnection *bool
	NoDB             bool
	Timeout          time.Duration
	ConnTimeout      time.Duration
	SlowQuery        time.Duration
	MaxRows          int64
	MaxRowsSet       bool

	Profile       string
	SaveProfile   string
	SavePassword  bool
	DeleteProfile string
	ListProfiles  bool
	ConfigFile    string

	TLS                      bool
	TLSCAFile                string
	TLSCertKeyFile           string
	TLSAllowInvalidCerts     bool
	TLSAllowInvalidHostnames bool

	Eval      []string
	Files     []string
	Shell     bool
	Quiet     bool
	NoHistory bool
	JSON      string // "", "relaxed", "canonical"
	NoColor   bool
	Version   bool
	Help      bool

	// Write safety (WriteGuard).
	ReadOnly bool
	DryRun   bool
	Yes      bool
}

// normalizePasswordArgs disambiguates "-p <value>" / "--password <value>" from
// the bare prompt form "-p" / "--password". pflag's NoOptDefVal makes a bare
// -p stop consuming arguments, which would otherwise turn "-p secret" into a
// prompt plus a positional database named "secret". A following non-flag token
// is rewritten into the "--password=value" form; a bare -p at the end (or
// followed by another flag) still requests an interactive prompt.
func normalizePasswordArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-p" || a == "--password" {
			if i+1 < len(args) {
				next := args[i+1]
				if next != "--" && !strings.HasPrefix(next, "-") {
					out = append(out, a+"="+next)
					i++
					continue
				}
			}
			out = append(out, a)
			continue
		}
		out = append(out, a)
	}
	return out
}

// normalizeOptionalValueArgs lets value-taking flags with pflag NoOptDefVal
// accept the documented "--flag value" form in addition to "--flag=value".
// Only explicit known values are rewritten so unrelated positionals are never
// consumed.
func normalizeOptionalValueArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if a == "--json" && i+1 < len(args) {
			next := args[i+1]
			if next == "relaxed" || next == "canonical" {
				out = append(out, "--json="+next)
				i++
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func defaultOptions() *Options {
	return &Options{
		Host:        "localhost",
		Port:        27017,
		Database:    "test",
		Timeout:     30 * time.Second,
		ConnTimeout: 10 * time.Second,
	}
}

// newFlagSet registers every CLI flag used by Parse. Completion generation and
// --help both derive from this same definition so new flags cannot drift.
func newFlagSet(opts *Options, directFlag *bool) *pflag.FlagSet {
	fs := pflag.NewFlagSet("mongo-go", pflag.ContinueOnError)
	fs.SortFlags = false

	fs.StringVar(&opts.Host, "host", opts.Host, "Server to connect to")
	fs.IntVar(&opts.Port, "port", opts.Port, "Port to connect to")
	fs.StringVarP(&opts.Username, "username", "u", "", "Username for authentication")
	fs.StringVarP(&opts.Password, "password", "p", "", "Password for authentication (omit value to prompt)")
	fs.Lookup("password").NoOptDefVal = "__PROMPT__"
	fs.StringVar(&opts.AuthDB, "authenticationDatabase", "", "User source database for authentication")
	fs.StringVar(&opts.AuthMech, "authenticationMechanism", "", "Authentication mechanism (SCRAM-SHA-256, SCRAM-SHA-1, X509, ...)")
	fs.BoolVar(directFlag, "directConnection", false, "Force direct connection to a single host")

	fs.StringVar(&opts.Profile, "profile", "", "Load connection settings from a saved profile")
	fs.StringVar(&opts.SaveProfile, "save-profile", "", "Save current connection settings as a profile and exit")
	fs.BoolVar(&opts.SavePassword, "save-password", false, "Encrypt and save password with --save-profile (machine-bound)")
	fs.StringVar(&opts.DeleteProfile, "delete-profile", "", "Delete a saved connection profile and exit")
	fs.BoolVar(&opts.ListProfiles, "list-profiles", false, "List saved connection profiles and exit")
	fs.StringVar(&opts.ConfigFile, "config", "", "Path to profiles config file (default ~/.mongo-go/profiles.json)")

	fs.BoolVar(&opts.TLS, "tls", false, "Use TLS for all connections")
	fs.StringVar(&opts.TLSCAFile, "tlsCAFile", "", "Certificate Authority file for TLS")
	fs.StringVar(&opts.TLSCertKeyFile, "tlsCertificateKeyFile", "", "PEM certificate/key file for TLS")
	fs.BoolVar(&opts.TLSAllowInvalidCerts, "tlsAllowInvalidCertificates", false, "Bypass validation for server certificates")
	fs.BoolVar(&opts.TLSAllowInvalidHostnames, "tlsAllowInvalidHostnames", false, "Bypass validation for server hostnames")

	fs.StringArrayVar(&opts.Eval, "eval", nil, "Evaluate JavaScript expression(s) and exit")
	fs.StringArrayVarP(&opts.Files, "file", "f", nil, "JavaScript file(s) to execute")
	fs.BoolVar(&opts.Shell, "shell", false, "Enter interactive REPL after running --eval or script files")
	fs.BoolVar(&opts.Quiet, "quiet", false, "Silence startup banner and non-essential output")
	fs.BoolVar(&opts.NoHistory, "no-history", false, "Disable persistent REPL history")
	fs.BoolVar(&opts.NoDB, "nodb", false, "Start shell without connecting to a database")
	fs.StringVar(&opts.JSON, "json", "", "Format output as Extended JSON (relaxed or canonical)")
	fs.Lookup("json").NoOptDefVal = "relaxed"
	fs.BoolVar(&opts.NoColor, "no-color", false, "Disable ANSI color output")
	fs.DurationVar(&opts.Timeout, "timeout", opts.Timeout, "Default timeout per database operation")
	fs.DurationVar(&opts.ConnTimeout, "connect-timeout", opts.ConnTimeout, "Timeout for initial connection and server selection")
	fs.DurationVar(&opts.SlowQuery, "slow-query", 0, "Warn when a query takes at least this duration (e.g. 500ms, 1s)")
	fs.Int64Var(&opts.MaxRows, "max-rows", 0, "Row limit for SQL SELECT without LIMIT (0 = unlimited; REPL default 1000)")
	fs.BoolVar(&opts.ReadOnly, "readonly", false, "Block all write operations (client-side guard)")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "Preview write operations on stderr without executing them")
	fs.BoolVarP(&opts.Yes, "yes", "y", false, "Skip confirmation prompts for destructive operations")
	fs.BoolVarP(&opts.Version, "version", "v", false, "Show version information")
	fs.BoolVarP(&opts.Help, "help", "h", false, "Show help message")
	return fs
}

// FlagSet returns a fresh FlagSet containing all mongo-go CLI flags with their
// default values. It does not parse arguments or touch profiles/environment.
func FlagSet() *pflag.FlagSet {
	opts := defaultOptions()
	var directFlag bool
	return newFlagSet(opts, &directFlag)
}

// CompletionCommandArgs reports whether args invoke the top-level completion
// subcommand, optionally preceded by global flags (for example --nodb or
// connection flags), and returns the arguments after "completion". It only
// parses flag syntax with a throwaway FlagSet: no profile is loaded, no file or
// environment is read, and no connection is attempted.
func CompletionCommandArgs(args []string) ([]string, bool) {
	opts := defaultOptions()
	var directFlag bool
	fs := newFlagSet(opts, &directFlag)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(normalizeOptionalValueArgs(normalizePasswordArgs(args))); err != nil {
		return nil, false
	}
	pos := fs.Args()
	if len(pos) == 0 || pos[0] != "completion" {
		return nil, false
	}
	return pos[1:], true
}

// Parse parses command-line arguments in mongosh-compatible style.
func Parse(args []string) (*Options, *pflag.FlagSet, error) {
	opts := defaultOptions()
	var directFlag bool
	fs := newFlagSet(opts, &directFlag)

	if err := fs.Parse(normalizeOptionalValueArgs(normalizePasswordArgs(args))); err != nil {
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

	if opts.SavePassword && opts.SaveProfile == "" {
		return nil, fs, fmt.Errorf("--save-password can only be used with --save-profile")
	}

	if opts.Profile != "" {
		if err := opts.applySavedProfile(fs); err != nil {
			return nil, fs, err
		}
	}

	if opts.Password == "__PROMPT__" {
		opts.Password = ""
		opts.PromptPassword = true
		opts.PasswordPromptExplicit = true
	} else if fs.Changed("password") {
		opts.PasswordExplicit = true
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
	if p.Password != "" || URIHasPassword(p.URI) {
		o.SecurityWarnings = append(o.SecurityWarnings,
			fmt.Sprintf("profile %q contains a plaintext password; move it to MONGO_GO_PASSWORD or re-save with --save-profile --save-password", o.Profile))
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
	if p.Username != "" && !fs.Changed("username") && o.Username == "" && !URIHasPassword(o.URI) {
		o.Username = p.Username
	}
	if p.PasswordEnc != "" && !fs.Changed("password") && !URIHasPassword(o.URI) {
		pw, err := DecryptProfilePassword(p.PasswordEnc)
		if err != nil {
			return fmt.Errorf("profile %q: %w", o.Profile, err)
		}
		o.Password = pw
		o.PasswordFromProfile = true
		o.PromptPassword = false
	} else if p.Password != "" && !fs.Changed("password") {
		o.Password = p.Password
		o.PasswordFromProfile = true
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
		o.ConnTimeout = d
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
				u.Host = formatHostPort(o.Host, o.Port)
			} else if isMultiHost {
				u.Host = replaceSeedPorts(u.Host, o.Port)
			} else {
				host := o.Host
				if h := u.Hostname(); h != "" {
					host = h
				}
				u.Host = formatHostPort(host, o.Port)
			}
		} else {
			// Only --host changed.
			if u.Scheme == "mongodb+srv" {
				u.Host = o.Host
			} else if isMultiHost {
				u.Host = formatHostPort(o.Host, o.Port)
			} else {
				port := u.Port()
				if port == "" {
					port = strconv.Itoa(o.Port)
				}
				u.Host = net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(o.Host, "["), "]"), port)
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

func formatHostPort(host string, port int) string {
	cleanHost := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	return net.JoinHostPort(cleanHost, strconv.Itoa(port))
}

func parseHostPortTarget(raw string) (host string, port int, hasPort bool, err error) {
	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			inner := raw[1 : len(raw)-1]
			if inner == "" {
				return "", 0, false, fmt.Errorf("invalid host %q", raw)
			}
			return inner, 0, false, nil
		}
		h, pStr, splitErr := net.SplitHostPort(raw)
		if splitErr != nil {
			return "", 0, false, fmt.Errorf("invalid host:port %q: %w", raw, splitErr)
		}
		p, convErr := strconv.Atoi(pStr)
		if convErr != nil || p <= 0 || p > 65535 {
			return "", 0, false, fmt.Errorf("invalid port %q in %q", pStr, raw)
		}
		return h, p, true, nil
	}

	// Bare IPv6 literal without brackets (e.g. "::1", "2001:db8::1").
	if strings.Count(raw, ":") >= 2 {
		if ip := net.ParseIP(raw); ip != nil {
			return raw, 0, false, nil
		}
		return "", 0, false, fmt.Errorf("invalid IPv6 host %q (wrap IPv6 address in brackets when specifying a port, e.g. [<ipv6>]:<port>)", raw)
	}

	if strings.Contains(raw, ":") {
		h, pStr, splitErr := net.SplitHostPort(raw)
		if splitErr != nil {
			return "", 0, false, fmt.Errorf("invalid host:port %q: %w", raw, splitErr)
		}
		p, convErr := strconv.Atoi(pStr)
		if convErr != nil || p <= 0 || p > 65535 {
			return "", 0, false, fmt.Errorf("invalid port %q in %q", pStr, raw)
		}
		return h, p, true, nil
	}

	return raw, 0, false, nil
}

func (o *Options) overrideURIHostPort(host string, port int, hasPort bool) error {
	u, err := url.Parse(o.URI)
	if err != nil {
		return fmt.Errorf("invalid connection URI %q: %w", o.URI, err)
	}
	cleanHost := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	isIPv6 := strings.Contains(cleanHost, ":")
	if hasPort || isIPv6 {
		if u.Scheme == "mongodb+srv" {
			u.Scheme = "mongodb"
		}
		effectivePort := port
		if !hasPort {
			if existing := u.Port(); existing != "" && !strings.Contains(u.Host, ",") {
				if parsed, err := strconv.Atoi(existing); err == nil && parsed > 0 {
					effectivePort = parsed
				}
			}
			if effectivePort <= 0 {
				effectivePort = o.Port
			}
		}
		u.Host = net.JoinHostPort(cleanHost, strconv.Itoa(effectivePort))
	} else if u.Scheme == "mongodb+srv" {
		u.Host = cleanHost
	} else {
		effectivePort := strconv.Itoa(o.Port)
		if !strings.Contains(u.Host, ",") {
			if existing := u.Port(); existing != "" {
				effectivePort = existing
			}
		}
		u.Host = net.JoinHostPort(cleanHost, effectivePort)
	}
	o.URI = u.String()
	return nil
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
		hostPart, dbPart, _ := strings.Cut(target, "/")
		if dbPart != "" {
			o.Database = dbPart
		}
		if hostPart != "" {
			host, port, hasPort, err := parseHostPortTarget(hostPart)
			if err != nil {
				return err
			}
			if host != "" {
				o.Host = host
			}
			if hasPort {
				o.Port = port
			}
			if o.URI != "" {
				if err := o.overrideURIHostPort(o.Host, port, hasPort); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if strings.Contains(target, ":") || strings.HasPrefix(target, "[") {
		host, port, hasPort, err := parseHostPortTarget(target)
		if err != nil {
			return err
		}
		if host != "" {
			o.Host = host
		}
		if hasPort {
			o.Port = port
		}
		if o.URI != "" {
			if err := o.overrideURIHostPort(o.Host, port, hasPort); err != nil {
				return err
			}
		}
		return nil
	}

	o.Database = target
	return nil
}

func (o *Options) buildURI() string {
	u := &url.URL{
		Scheme: "mongodb",
		Host:   formatHostPort(o.Host, o.Port),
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

// HasPasswordToStrip reports whether the parsed options carry a plaintext
// password (explicit -p value, legacy profile password, or a URI password)
// that must be stripped when saving a profile. Bare -p without a value and
// password-free connections return false.
func (o *Options) HasPasswordToStrip() bool {
	return o.Password != "" || o.PasswordExplicit || o.PasswordFromProfile || URIHasPassword(o.URI)
}

// ExtractPassword returns the plaintext password supplied via CLI flags,
// a loaded profile, or an embedded URI password, if any.
func (o *Options) ExtractPassword() string {
	if o.Password != "" {
		return o.Password
	}
	if pw, ok := URIPassword(o.URI); ok && pw != "" {
		return pw
	}
	return ""
}

// ApplyResolvedPassword stores a password obtained from MONGO_GO_PASSWORD or an
// interactive prompt so client.Connect can build authentication credentials.
// For a username-only URI (for example a saved profile whose password was
// stripped), the username and authSource/authMechanism are derived from the URI.
func (o *Options) ApplyResolvedPassword(password string) {
	o.Password = password
	o.PromptPassword = false
	extractedUser := false
	if o.Username == "" {
		if username := URIUsername(o.URI); username != "" {
			o.Username = username
			extractedUser = true
		}
	}
	// Only derive authSource/authMechanism from the URI when the username came
	// from a username-only URI (e.g. a saved profile). Flag-based -u credentials
	// keep their existing default authSource behavior in client.buildClientOptions.
	if extractedUser && o.Username != "" && o.URI != "" && (o.AuthDB == "" || o.AuthMech == "") {
		if u, err := url.Parse(o.URI); err == nil {
			if o.AuthDB == "" {
				if src := u.Query().Get("authSource"); src != "" {
					o.AuthDB = src
				} else if db := strings.TrimPrefix(u.Path, "/"); db != "" {
					o.AuthDB = db
				} else if !strings.EqualFold(o.AuthMech, "MONGODB-X509") {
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
}

// NeedsPassword reports whether authentication requires a password that has not
// yet been supplied. Username-only URIs and X.509 URIs are handled correctly.
func (o *Options) NeedsPassword() bool {
	if o.NoDB || o.Password != "" {
		return false
	}
	if o.Username != "" {
		if strings.EqualFold(o.AuthMech, "MONGODB-X509") {
			return false
		}
		return true
	}
	if o.URI != "" && URIUsernameNeedsPassword(o.URI) {
		mech := o.AuthMech
		if u, err := url.Parse(o.URI); err == nil {
			if mech == "" {
				mech = u.Query().Get("authMechanism")
			}
		}
		if strings.EqualFold(mech, "MONGODB-X509") {
			return false
		}
		return true
	}
	return false
}

// ParseConnectURI parses a runtime \connect <mongodb-uri> argument through the
// same URI parsing path used at startup. Only mongodb:// and mongodb+srv://
// URIs are accepted; profiles/aliases and bare host/db forms are rejected.
// Unless the URI names a database, the default database is "test" (never the
// previous session's database). Process-level connection preferences from base
// (timeouts and TLS flags) are inherited only when the URI does not explicitly
// specify tls/ssl; an explicit URI tls/ssl setting is authoritative for all TLS
// helper fields. Credentials and connection identity come exclusively from the URI.
func ParseConnectURI(raw string, base *Options) (*Options, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf(`\connect requires a MongoDB URI (usage: \connect <mongodb-uri>)`)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, fmt.Errorf(`invalid \connect URI: expected a single MongoDB URI without whitespace (usage: \connect <mongodb-uri>)`)
	}
	if !strings.HasPrefix(trimmed, "mongodb://") && !strings.HasPrefix(trimmed, "mongodb+srv://") {
		return nil, fmt.Errorf(`invalid \connect URI: only mongodb:// and mongodb+srv:// URIs are supported (connection profiles/aliases are not available in \connect)`)
	}

	opts, _, err := Parse([]string{trimmed})
	if err != nil {
		return nil, fmt.Errorf("invalid \\connect URI: %s", RedactText(err.Error()))
	}
	if opts.URI == "" {
		return nil, fmt.Errorf(`invalid \connect URI: only mongodb:// and mongodb+srv:// URIs are supported`)
	}
	if opts.Database == "" {
		opts.Database = "test"
	}

	if base != nil {
		opts.Timeout = base.Timeout
		opts.ConnTimeout = base.ConnTimeout
		opts.SlowQuery = base.SlowQuery

		u, uerr := url.Parse(trimmed)
		if uerr == nil {
			q := u.Query()
			if queryHasKeyFold(q, "tls") || queryHasKeyFold(q, "ssl") {
				// An explicit URI tls/ssl switch is authoritative for all TLS
				// settings: clear inherited CLI TLS helpers so a residual
				// tlsCAFile/cert/allow-invalid flag cannot force TLS back on
				// (for example ?tls=false overriding --tls --tlsCAFile).
				opts.TLS = false
				opts.TLSCAFile = ""
				opts.TLSCertKeyFile = ""
				opts.TLSAllowInvalidCerts = false
				opts.TLSAllowInvalidHostnames = false
			} else {
				opts.TLS = base.TLS
				if !queryHasKeyFold(q, "tlsCAFile") {
					opts.TLSCAFile = base.TLSCAFile
				}
				if !queryHasKeyFold(q, "tlsCertificateKeyFile") {
					opts.TLSCertKeyFile = base.TLSCertKeyFile
				}
				if !queryHasKeyFold(q, "tlsAllowInvalidCertificates") {
					opts.TLSAllowInvalidCerts = base.TLSAllowInvalidCerts
				}
				if !queryHasKeyFold(q, "tlsAllowInvalidHostnames") {
					opts.TLSAllowInvalidHostnames = base.TLSAllowInvalidHostnames
				}
			}
		}
	}
	return opts, nil
}

func queryHasKeyFold(q url.Values, key string) bool {
	for k := range q {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}
