package main

import (
	"encoding/json"
	"strings"

	"github.com/wgzhao/mongo-go/internal/sql"
)

type explainResult struct {
	OK         bool     `json:"ok"`
	Kind       string   `json:"kind,omitempty"`
	Collection string   `json:"collection,omitempty"`
	Output     string   `json:"output,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
	Stage      string   `json:"stage,omitempty"`
	Error      string   `json:"error,omitempty"`
}

func explainSQL(input string) string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return marshalResult(explainResult{
			OK:    false,
			Stage: "parse",
			Error: "enter a SQL statement to compile",
		})
	}

	stmts := sql.SplitStatements(trimmed)
	var outputs []string
	var warnings []string
	var lastKind, lastCollection string

	for _, raw := range stmts {
		if sql.IsSQLCommentOrBlank(raw) {
			continue
		}
		stmt, err := sql.ParseStmt(raw)
		if err != nil {
			return marshalResult(explainResult{
				OK:    false,
				Stage: "parse",
				Error: err.Error(),
			})
		}
		plan, err := sql.CompileStmt(stmt)
		if err != nil {
			return marshalResult(explainResult{
				OK:    false,
				Stage: "compile",
				Error: err.Error(),
			})
		}
		outputs = append(outputs, plan.FormatExplain())
		warnings = append(warnings, plan.Warnings...)
		lastKind = string(plan.Kind)
		lastCollection = plan.Collection
	}

	if len(outputs) == 0 {
		return marshalResult(explainResult{
			OK:    false,
			Stage: "parse",
			Error: "enter a SQL statement to compile",
		})
	}

	return marshalResult(explainResult{
		OK:         true,
		Kind:       lastKind,
		Collection: lastCollection,
		Output:     strings.Join(outputs, "\n\n"),
		Warnings:   warnings,
	})
}

func marshalResult(res explainResult) string {
	b, err := json.Marshal(res)
	if err != nil {
		return `{"ok":false,"stage":"internal","error":"failed to encode result"}`
	}
	return string(b)
}
