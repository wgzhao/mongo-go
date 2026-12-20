package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactURIFixedSnapshots(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "replica_set_password",
			in:   "mongodb://alice:Secret123@db1:27017,db2:27017/shop?replicaSet=rs0",
			want: "mongodb://alice:***@db1:27017,db2:27017/shop?replicaSet=rs0",
		},
		{
			name: "srv_percent_encoded_password",
			in:   "mongodb+srv://svc:p%40ss%2Fword@cluster0.example.net/app",
			want: "mongodb+srv://svc:***@cluster0.example.net/app",
		},
		{
			name: "at_inside_password_split_last_at",
			in:   "mongodb://u:p@ss@h1,h2/db",
			want: "mongodb://u:***@h1,h2/db",
		},
		{
			name: "username_only_unchanged",
			in:   "mongodb://u@h1/db",
			want: "mongodb://u@h1/db",
		},
		{
			name: "no_userinfo_unchanged",
			in:   "mongodb://h1/db",
			want: "mongodb://h1/db",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactURI(tc.in); got != tc.want {
				t.Fatalf("RedactURI(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Redaction is idempotent.
			if got := RedactURI(tc.want); got != tc.want {
				t.Fatalf("RedactURI idempotence failed for %q: %q", tc.want, got)
			}
		})
	}
}

func TestRedactCommandDBAuthSnapshots(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "double_quotes",
			in:   `db.auth("u","p@ss")`,
			want: `db.auth("u","***")`,
		},
		{
			name: "getSiblingDB_auth",
			in:   `db.getSiblingDB("admin").auth("root","Secret!")`,
			want: `db.getSiblingDB("admin").auth("root","***")`,
		},
		{
			name: "connect_uri_then_auth",
			in:   `connect("mongodb://u:p@h/db").auth("u","p")`,
			want: `connect("mongodb://u:***@h/db").auth("u","***")`,
		},
		{
			name: "getSiblingDB_single_quotes",
			in:   `db.getSiblingDB('admin').auth('root', 'Secret!')`,
			want: `db.getSiblingDB('admin').auth('root', '***')`,
		},
		{
			name: "escaped_quote_in_password",
			in:   `db.auth("u","p\"ss")`,
			want: `db.auth("u","***")`,
		},
		{
			name: "non_string_second_arg_unchanged",
			in:   `db.auth("u", passwordVar)`,
			want: `db.auth("u", passwordVar)`,
		},
		{
			name: "three_arg_call_unchanged",
			in:   `.auth("u", "p", { mechanism: "SCRAM-SHA-256" })`,
			want: `.auth("u", "p", { mechanism: "SCRAM-SHA-256" })`,
		},
		{
			name: "three_arg_mechanism_double_quotes",
			in:   `db.auth("u","p@ss","SCRAM-SHA-256")`,
			want: `db.auth("u","***","SCRAM-SHA-256")`,
		},
		{
			name: "three_arg_mechanism_single_quotes",
			in:   `db.getSiblingDB('admin').auth('root', 'Secret!', 'SCRAM-SHA-1')`,
			want: `db.getSiblingDB('admin').auth('root', '***', 'SCRAM-SHA-1')`,
		},
		{
			name: "three_arg_mechanism_spaces_preserved",
			in:   `db.auth( "u" , "p" , "MONGODB-X509" )`,
			want: `db.auth( "u" , "***" , "MONGODB-X509" )`,
		},
		{
			name: "single_quotes",
			in:   `db.auth('u','p@ss')`,
			want: `db.auth('u','***')`,
		},
		{
			name: "spaces_preserved",
			in:   `db.auth( "u" , "p@ss" )`,
			want: `db.auth( "u" , "***" )`,
		},
		{
			name: "uri_in_command",
			in:   `connect("mongodb://alice:Secret123@db1:27017/shop")`,
			want: `connect("mongodb://alice:***@db1:27017/shop")`,
		},
		{
			name: "at_in_uri_password_command",
			in:   `db.auth("u","p@ss") // mongodb://u:p@ss@h1,h2/db`,
			want: `db.auth("u","***") // mongodb://u:***@h1,h2/db`,
		},
		{
			name: "plain_command_unchanged",
			in:   `db.users.find({ name: "Alice" })`,
			want: `db.users.find({ name: "Alice" })`,
		},
		{
			name: "username_only_uri_unchanged",
			in:   `mongodb://u@h1/db`,
			want: `mongodb://u@h1/db`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactCommand(tc.in); got != tc.want {
				t.Fatalf("RedactCommand(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := RedactText(tc.in); got != tc.want {
				t.Fatalf("RedactText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRedactTextDriverError(t *testing.T) {
	in := `failed using mongodb://bob:topSecret@localhost:27017/db: timeout; db.auth("u","p@ss")`
	got := RedactText(in)
	if strings.Contains(got, "topSecret") || strings.Contains(got, "p@ss") {
		t.Fatalf("RedactText leaked secret: %q", got)
	}
	if !strings.Contains(got, "mongodb://bob:***@localhost:27017/db") || !strings.Contains(got, `db.auth("u","***")`) {
		t.Fatalf("unexpected redacted text: %q", got)
	}
}

func TestCleanHistoryFileAtomicRedaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".mongo-go_history")
	content := strings.Join([]string{
		`db.users.find()`,
		`connect("mongodb://alice:Secret123@db1:27017/shop")`,
		`\connect mongodb://alice:Secret123@db1:27017/shop`,
		`db.auth("u","p@ss")`,
		`db.auth('u', 'p@ss')`,
		`db.getSiblingDB("admin").auth("root","Secret!")`,
		`connect("mongodb://u:p@h/db").auth("u","p")`,
		`mongodb://u@h1/db`,
		`mongodb://h1/db`,
		`db.users.findone()`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}

	changed, err := CleanHistoryFile(path)
	if err != nil {
		t.Fatalf("CleanHistoryFile: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true")
	}
	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	want := strings.Join([]string{
		`db.users.find()`,
		`connect("mongodb://alice:***@db1:27017/shop")`,
		`\connect mongodb://alice:***@db1:27017/shop`,
		`db.auth("u","***")`,
		`db.auth('u', '***')`,
		`db.getSiblingDB("admin").auth("root","***")`,
		`connect("mongodb://u:***@h/db").auth("u","***")`,
		`mongodb://u@h1/db`,
		`mongodb://h1/db`,
		`db.users.findone()`,
	}, "\n") + "\n"
	if string(gotBytes) != want {
		t.Fatalf("cleaned history mismatch:\n--- got ---\n%s\n--- want ---\n%s", gotBytes, want)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("rewritten history mode = %o, want 0600", perm)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, ent := range entries {
		if strings.Contains(ent.Name(), ".tmp") {
			t.Fatalf("leftover temp file after atomic rewrite: %s", ent.Name())
		}
	}

	// Second run is a no-op.
	changed, err = CleanHistoryFile(path)
	if err != nil {
		t.Fatalf("CleanHistoryFile second: %v", err)
	}
	if changed {
		t.Fatal("expected changed=false on already-clean history")
	}
}

func TestCleanHistoryFileNoSecretsAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing_history")
	changed, err := CleanHistoryFile(missing)
	if err != nil || changed {
		t.Fatalf("missing history: changed=%v err=%v", changed, err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing history file should not be created, stat err=%v", err)
	}

	path := filepath.Join(dir, "history")
	const content = "db.users.find()\nshow dbs\n"
	if err := os.WriteFile(path, []byte(content), 0640); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	changed, err = CleanHistoryFile(path)
	if err != nil || changed {
		t.Fatalf("clean history: changed=%v err=%v", changed, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != content {
		t.Fatalf("clean history was modified: %q", got)
	}
}

func TestRedactURIQueryPasswordAndCLIPasswordArgs(t *testing.T) {
	uriCases := []struct {
		in   string
		want string
	}{
		{
			in:   "mongodb://alice:Secret123@db1:27017/shop?password=QuerySecret&authSource=admin",
			want: "mongodb://alice:***@db1:27017/shop?password=***&authSource=admin",
		},
		{
			in:   "mongodb+srv://cluster.example.net/shop?authSource=admin&password=OnlyQuery",
			want: "mongodb+srv://cluster.example.net/shop?authSource=admin&password=***",
		},
		{
			in:   "mongodb://alice:***@db1/shop?password=***",
			want: "mongodb://alice:***@db1/shop?password=***",
		},
	}
	for _, tc := range uriCases {
		if got := RedactURI(tc.in); got != tc.want {
			t.Fatalf("RedactURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := RedactURI(tc.want); got != tc.want {
			t.Fatalf("RedactURI idempotence failed for %q", tc.want)
		}
	}

	cmdCases := []struct {
		in   string
		want string
		leak string
	}{
		{
			in:   `\connect mongodb://alice:SuperSecret@db1/shop?password=QuerySecret`,
			want: `\connect mongodb://alice:***@db1/shop?password=***`,
			leak: "SuperSecret",
		},
		{
			in:   `mongo-go --password FlagSecret --nodb`,
			want: `mongo-go --password *** --nodb`,
			leak: "FlagSecret",
		},
		{
			in:   `mongo-go --password=FlagSecret2 --nodb`,
			want: `mongo-go --password=*** --nodb`,
			leak: "FlagSecret2",
		},
		{
			in:   `mongo-go -u alice -p ShortSecret mydb`,
			want: `mongo-go -u alice -p *** mydb`,
			leak: "ShortSecret",
		},
		{
			in:   `MONGO_GO_PASSWORD=EnvSecret mongo-go`,
			want: `MONGO_GO_PASSWORD=*** mongo-go`,
			leak: "EnvSecret",
		},
	}
	for _, tc := range cmdCases {
		for name, got := range map[string]string{
			"RedactCommand": RedactCommand(tc.in),
			"RedactText":    RedactText(tc.in),
		} {
			if got != tc.want {
				t.Fatalf("%s(%q) = %q, want %q", name, tc.in, got, tc.want)
			}
			if strings.Contains(got, tc.leak) {
				t.Fatalf("%s leaked %q in %q", name, tc.leak, got)
			}
			if again := RedactCommand(got); again != got {
				t.Fatalf("redaction not idempotent: %q -> %q", got, again)
			}
		}
	}
}

func TestRedactPasswordArgsDoesNotMisidentifyJSPartialExpressions(t *testing.T) {
	unchanged := []string{
		`let x = total -pageSize`,
		`a -p1`,
		`const ratio = total -pageSize / 2`,
		`db.users.find({ score: total -pageSize })`,
	}
	for _, line := range unchanged {
		if got := RedactCommand(line); got != line {
			t.Fatalf("RedactCommand(%q) = %q, want unchanged", line, got)
		}
		if got := RedactText(line); got != line {
			t.Fatalf("RedactText(%q) = %q, want unchanged", line, got)
		}
	}

	cliCases := []struct {
		in   string
		want string
	}{
		{`mongo-go -pSecret --nodb`, `mongo-go -p*** --nodb`},
		{`mongo-go -u alice -pShortSecret mydb`, `mongo-go -u alice -p*** mydb`},
		{`-pSecret`, `-p***`},
		{`mongosh -pOtherSecret`, `mongosh -p***`},
	}
	for _, tc := range cliCases {
		if got := RedactCommand(tc.in); got != tc.want {
			t.Fatalf("RedactCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := RedactText(tc.in); got != tc.want {
			t.Fatalf("RedactText(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if strings.Contains(RedactCommand(tc.in), "Secret") {
			t.Fatalf("redaction leaked secret in %q", RedactCommand(tc.in))
		}
	}
}
