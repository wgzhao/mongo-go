package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Profile stores a named MongoDB connection configuration.
type Profile struct {
	URI                      string `json:"uri,omitempty"`
	Host                     string `json:"host,omitempty"`
	Port                     int    `json:"port,omitempty"`
	Database                 string `json:"database,omitempty"`
	Username                 string `json:"username,omitempty"`
	Password                 string `json:"password,omitempty"`
	AuthDB                   string `json:"auth_db,omitempty"`
	AuthMech                 string `json:"auth_mech,omitempty"`
	DirectConnection         *bool  `json:"direct_connection,omitempty"`
	TLS                      bool   `json:"tls,omitempty"`
	TLSCAFile                string `json:"tls_ca_file,omitempty"`
	TLSCertKeyFile           string `json:"tls_cert_key_file,omitempty"`
	TLSAllowInvalidCerts     bool   `json:"tls_allow_invalid_certs,omitempty"`
	TLSAllowInvalidHostnames bool   `json:"tls_allow_invalid_hostnames,omitempty"`
	Timeout                  string `json:"timeout,omitempty"`
	ConnectTimeout           string `json:"connect_timeout,omitempty"`
	SlowQuery                string `json:"slow_query,omitempty"`
}

// ProfileStore represents the JSON file storing named connection profiles.
type ProfileStore struct {
	Profiles map[string]Profile `json:"profiles"`
}

// DefaultProfilePath returns the default path for saved connection profiles.
// It honors the MONGO_GO_CONFIG environment variable if set.
func DefaultProfilePath() (string, error) {
	if envPath := strings.TrimSpace(os.Getenv("MONGO_GO_CONFIG")); envPath != "" {
		return envPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".mongo-go", "profiles.json"), nil
}

// ResolveProfilePath returns explicitPath if non-empty, otherwise DefaultProfilePath.
func ResolveProfilePath(explicitPath string) (string, error) {
	p := strings.TrimSpace(explicitPath)
	if p != "" {
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		return p, nil
	}
	return DefaultProfilePath()
}

// LoadProfileStore loads profiles from path. If the file does not exist, an empty store is returned.
func LoadProfileStore(path string) (*ProfileStore, error) {
	store := &ProfileStore{Profiles: make(map[string]Profile)}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("read profiles %q: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return store, nil
	}
	if err := json.Unmarshal(data, store); err != nil {
		return nil, fmt.Errorf("parse profiles %q: %w", path, err)
	}
	if store.Profiles == nil {
		store.Profiles = make(map[string]Profile)
	}
	return store, nil
}

// SaveProfileStore atomically writes profiles to path with restrictive 0600 permissions,
// tightening permissions even if the target file already existed with broader modes.
func SaveProfileStore(path string, store *ProfileStore) error {
	if store.Profiles == nil {
		store.Profiles = make(map[string]Profile)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create profile dir %q: %w", dir, err)
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profiles: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".profiles-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp profile file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp profile file %q: %w", tmpPath, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp profile file %q: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp profile file %q: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp profile file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace profiles %q: %w", path, err)
	}
	cleanup = false
	if err := os.Chmod(path, 0600); err != nil {
		return fmt.Errorf("chmod profiles %q: %w", path, err)
	}
	return nil
}

// ValidateProfileName checks that a profile name is non-empty and contains no whitespace.
func ValidateProfileName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, " \t\r\n/\\") {
		return fmt.Errorf("invalid profile name %q: must be non-empty without whitespace or slashes", name)
	}
	return nil
}

// ProfileFromOptions builds a storable Profile from parsed Options.
func ProfileFromOptions(o *Options) Profile {
	p := Profile{
		Database:                 o.Database,
		Username:                 o.Username,
		Password:                 o.Password,
		AuthDB:                   o.AuthDB,
		AuthMech:                 o.AuthMech,
		DirectConnection:         o.DirectConnection,
		TLS:                      o.TLS,
		TLSCAFile:                o.TLSCAFile,
		TLSCertKeyFile:           o.TLSCertKeyFile,
		TLSAllowInvalidCerts:     o.TLSAllowInvalidCerts,
		TLSAllowInvalidHostnames: o.TLSAllowInvalidHostnames,
	}
	if o.URI != "" {
		p.URI = o.URI
	} else {
		p.Host = o.Host
		p.Port = o.Port
	}
	if o.Timeout > 0 && o.Timeout != 30*time.Second {
		p.Timeout = o.Timeout.String()
	}
	if o.ConnTimout > 0 && o.ConnTimout != 10*time.Second {
		p.ConnectTimeout = o.ConnTimout.String()
	}
	if o.SlowQuery > 0 {
		p.SlowQuery = o.SlowQuery.String()
	}
	return p
}

// RedactedSummary returns a password-masked display string for the profile.
func (p Profile) RedactedSummary() string {
	if p.URI != "" {
		return RedactURI(p.URI)
	}
	host := p.Host
	if host == "" {
		host = "localhost"
	}
	port := p.Port
	if port <= 0 {
		port = 27017
	}
	db := p.Database
	if db == "" {
		db = "test"
	}
	u := &url.URL{
		Scheme: "mongodb",
		Host:   fmt.Sprintf("%s:%d", host, port),
		Path:   "/" + db,
	}
	if p.Username != "" {
		if p.Password != "" {
			u.User = url.UserPassword(p.Username, p.Password)
		} else {
			u.User = url.User(p.Username)
		}
	}
	return RedactURI(u.String())
}

// Names returns all profile names in sorted order.
func (s *ProfileStore) Names() []string {
	names := make([]string, 0, len(s.Profiles))
	for k := range s.Profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// RedactURI masks any password embedded in a MongoDB connection URI.
func RedactURI(rawURI string) string {
	if rawURI == "" {
		return ""
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return rawURI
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
