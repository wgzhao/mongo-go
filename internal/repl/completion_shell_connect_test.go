package repl

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

type engineEnvCompletionSource struct {
	*completionFake
	env completionEnvironment
}

func (s engineEnvCompletionSource) CompletionCurrentDB() string  { return s.env.CompletionCurrentDB() }
func (s engineEnvCompletionSource) CompletionGeneration() uint64 { return s.env.CompletionGeneration() }
func (s engineEnvCompletionSource) CompletionRevision() uint64   { return s.env.CompletionRevision() }
func (s engineEnvCompletionSource) CompletionJSVariables() []string {
	return s.env.CompletionJSVariables()
}

func completionFakeDriverSession(t *testing.T, uri string) *client.Session {
	t.Helper()
	opts, err := config.ParseConnectURI(uri, nil)
	if err != nil {
		t.Fatalf("ParseConnectURI(%q): %v", uri, err)
	}
	mc, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:27017/?directConnection=true"))
	if err != nil {
		t.Fatalf("mongo.Connect fake: %v", err)
	}
	s := client.NewSession(mc, opts)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func TestCompletionCacheDropsStartupConnectionAfterInitConnect(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect --nodb: %v", err)
	}
	var out bytes.Buffer
	eng := engine.New(sess, output.New(&out, "", false))
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})

	// Startup connection A.
	sess.Adopt(completionFakeDriverSession(t, "mongodb://hostA:27017/dbA"))
	eng.SetConnectBase(opts)
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		return completionFakeDriverSession(t, o.URI), nil
	})

	f := newCompletionFake()
	f.collections["dbA"] = []string{"usersA"}
	f.collections["dbB"] = []string{"ordersB"}
	c := &completer{provider: engineEnvCompletionSource{completionFake: f, env: eng}}

	got, _ := completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"usersA"}) {
		t.Fatalf("initial completion = %v, want [usersA]", got)
	}
	if _, colls, _ := f.calls(); colls != 1 {
		t.Fatalf("initial collection calls = %d, want 1", colls)
	}

	// Simulate --shell init script switching A -> B; the REPL completer must
	// rebuild from B and never serve the cached A catalog.
	if _, err := eng.Eval(`\connect mongodb://hostB:27017/dbB`); err != nil {
		t.Fatalf("init \\connect: %v", err)
	}
	got, _ = completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"ordersB"}) {
		t.Fatalf("post-init-connect completion = %v, want [ordersB]", got)
	}
	if _, colls, _ := f.calls(); colls != 2 {
		t.Fatalf("collection calls after init connect = %d, want 2", colls)
	}

	// The final connection's database and method candidates are used too.
	got, _ = completeSuffixes(t, c, "db.")
	assertContainsAll(t, got, "getName()")
	for _, cand := range got {
		if cand == "usersA" {
			t.Fatalf("stale startup connection collection remained after init \\connect: %v", got)
		}
	}
}
