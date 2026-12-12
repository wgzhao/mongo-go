package repl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/ergochat/readline"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/engine"
)

type completer struct {
	eng *engine.Engine
}

var (
	topCommands = []string{
		"show dbs", "show databases", "show collections", "show tables",
		"show users", "show roles", "show profile", "show log",
		"use ", "help", "it", "cls", "exit", "quit",
		"SELECT ", "INSERT INTO ", "UPDATE ", "DELETE FROM ", "EXPLAIN ",
		"\\format table", "\\format json", "\\sql",
		"db.", "rs.", "sh.",
	}
	dbMethods = []string{
		"getName()", "getSiblingDB(", "getCollection(", "getCollectionNames()",
		"getCollectionInfos()", "createCollection(", "dropDatabase()",
		"runCommand(", "adminCommand(", "stats()", "version()",
		"serverStatus()", "hostInfo()", "hello()", "currentOp()", "killOp(",
		"getProfilingStatus()", "setProfilingLevel(", "getUsers()", "createUser(", "dropUser(",
	}
	rsMethods   = []string{"status()", "conf()", "hello()", "isMaster()"}
	shMethods   = []string{"status()", "getBalancerState()", "isBalancerRunning()"}
	collMethods = []string{
		"find(", "findOne(", "insertOne(", "insertMany(", "insert(",
		"updateOne(", "updateMany(", "update(", "replaceOne(",
		"deleteOne(", "deleteMany(", "remove(", "bulkWrite(",
		"findOneAndUpdate(", "findOneAndReplace(", "findOneAndDelete(",
		"countDocuments(", "count(", "estimatedDocumentCount()", "distinct(", "aggregate(",
		"createIndex(", "createIndexes(", "getIndexes()", "dropIndex(", "dropIndexes()",
		"drop()", "stats()", "dataSize()", "storageSize()", "totalIndexSize()",
		"totalSize()", "isCapped()", "validate()", "renameCollection(",
	}
)

func (c *completer) Do(line []rune, pos int) ([][]rune, int) {
	prefix := string(line[:pos])
	var candidates []string
	var matchPrefix string

	switch {
	case strings.HasPrefix(prefix, "use "):
		matchPrefix = strings.TrimPrefix(prefix, "use ")
		candidates = c.eng.DatabaseNames()
	case strings.HasPrefix(prefix, "rs."):
		matchPrefix = strings.TrimPrefix(prefix, "rs.")
		candidates = rsMethods
	case strings.HasPrefix(prefix, "sh."):
		matchPrefix = strings.TrimPrefix(prefix, "sh.")
		candidates = shMethods
	case strings.HasPrefix(prefix, "db."):
		rest := strings.TrimPrefix(prefix, "db.")
		if idx := strings.LastIndex(rest, "."); idx >= 0 {
			matchPrefix = rest[idx+1:]
			candidates = collMethods
		} else {
			matchPrefix = rest
			candidates = append(append([]string{}, dbMethods...), c.eng.CollectionNames()...)
		}
	default:
		matchPrefix = prefix
		candidates = topCommands
	}

	var results [][]rune
	for _, cand := range candidates {
		if strings.HasPrefix(cand, matchPrefix) {
			results = append(results, []rune(strings.TrimPrefix(cand, matchPrefix)))
		}
	}
	return results, len([]rune(matchPrefix))
}

func Run(session *client.Session, eng *engine.Engine) error {
	histFile := ""
	if home, err := os.UserHomeDir(); err == nil {
		histFile = filepath.Join(home, ".mongo_go_history")
	}

	rl, err := readline.NewFromConfig(&readline.Config{
		Prompt:          session.Prompt(),
		HistoryFile:     histFile,
		HistoryLimit:    1000,
		AutoComplete:    &completer{eng: eng},
		InterruptPrompt: "^C",
		EOFPrompt:       "exit",
	})
	if err != nil {
		return fmt.Errorf("init readline: %w", err)
	}
	defer rl.Close()

	// Ctrl+C during an active database operation cancels only that operation.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	go func() {
		for range sigCh {
			if session.CancelActiveOp() {
				fmt.Fprintln(os.Stderr, "\nOperation cancelled.")
			}
		}
	}()

	var buf strings.Builder
	for {
		if buf.Len() == 0 {
			rl.SetPrompt(session.Prompt())
		} else {
			rl.SetPrompt("... ")
		}

		line, err := rl.ReadLine()
		if err != nil {
			if errors.Is(err, readline.ErrInterrupt) {
				buf.Reset()
				continue
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		code := buf.String()
		if engine.IsIncomplete(code) {
			continue
		}
		buf.Reset()

		shouldExit, evalErr := eng.Eval(code)
		if evalErr != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", evalErr)
		}
		if shouldExit {
			return nil
		}
	}
}
