package engine

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
	"github.com/wgzhao/mongo-go/mongosql"
)

func (e *Engine) handleSQL(query string) error {
	return e.handleSQLAt(query, 1, 1)
}

func (e *Engine) handleSQLAt(query string, baseLine, baseCol int) error {
	stmt, err := sql.ParseStmtAt(query, baseLine, baseCol)
	if err != nil {
		return err
	}
	plan, err := sql.CompileStmt(stmt)
	if err != nil {
		return fmt.Errorf("SQL compile error: %w", err)
	}

	if stmt.IsExplainAnalyze() {
		return e.handleSQLExplainAnalyze(stmt, plan)
	}

	if stmt.IsExplain() {
		if e.watchCollector != nil {
			e.watchCollector.AddRaw(plan.FormatExplain())
			if len(plan.Warnings) > 0 {
				e.watchCollector.warnings = append(e.watchCollector.warnings, plan.Warnings...)
			}
			return nil
		}
		fmt.Fprintln(e.out, plan.FormatExplain())
		e.printPlanWarnings(plan.Warnings)
		return nil
	}

	if isSQLWritePlan(plan) {
		dec, gerr := e.checkSQLWritePlan(plan)
		if gerr != nil {
			return gerr
		}
		if dec != GuardAllow {
			return nil
		}
	}

	if !e.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}

	ctx, cancel := e.session.OpContext()
	defer cancel()

	coll := e.session.Database().Collection(plan.Collection)

	switch plan.Kind {
	case sql.PlanFind, sql.PlanAggregate:
		var (
			mc               *mongo.Cursor
			effectiveMaxRows int64
			emptyRow         bson.D
		)
		if plan.Limit == nil || *plan.Limit > 0 {
			if plan.Limit == nil && e.maxRows > 0 {
				effectiveMaxRows = e.maxRows
			}
			if plan.Kind == sql.PlanFind {
				findOpts := options.Find()
				if len(plan.Projection) > 0 {
					findOpts.SetProjection(plan.Projection)
				}
				if len(plan.Sort) > 0 {
					findOpts.SetSort(plan.Sort)
				}
				if plan.Skip != nil {
					findOpts.SetSkip(*plan.Skip)
				}
				if plan.Limit != nil {
					findOpts.SetLimit(*plan.Limit)
				} else if effectiveMaxRows > 0 {
					findOpts.SetLimit(effectiveMaxRows + 1)
				}
				mc, err = coll.Find(ctx, plan.Filter, findOpts)
				if err != nil {
					return err
				}
			} else {
				pipeline := plan.Pipeline
				if effectiveMaxRows > 0 {
					pipeline = append(append([]bson.D(nil), plan.Pipeline...), bson.D{{Key: "$limit", Value: effectiveMaxRows + 1}})
				}
				mc, err = coll.Aggregate(ctx, pipeline, options.Aggregate().SetAllowDiskUse(true))
				if err != nil {
					return err
				}
				if len(plan.EmptyAggregateRow) > 0 && (plan.Skip == nil || *plan.Skip == 0) {
					emptyRow = plan.EmptyAggregateRow
				}
			}
		}
		var iter docIterator
		if mc != nil {
			iter = mc
		}
		cancel()
		sqlCur := newSQLCursor(e, iter, plan.Columns, e.sqlFormat, e.sqlPageSize, effectiveMaxRows, emptyRow, plan.Warnings)
		return e.streamSQLCursor(sqlCur)
	case sql.PlanInsert, sql.PlanUpsert, sql.PlanUpdate, sql.PlanDelete:
		res, err := mongosql.ExecPlan(ctx, e.session.Database(), toMongoSQLPlan(plan), mongosql.WithAllowDestructive(true))
		if err != nil {
			return err
		}
		e.printSQLValue(formatSQLWriteResult(plan, res))
		e.printPlanWarnings(res.Warnings)
		return nil
	}

	return nil
}

func isSQLWritePlan(plan *sql.Plan) bool {
	switch plan.Kind {
	case sql.PlanInsert, sql.PlanUpsert, sql.PlanUpdate, sql.PlanDelete:
		return true
	}
	return false
}

func (e *Engine) checkSQLWritePlan(plan *sql.Plan) (GuardDecision, error) {
	label := strings.ToUpper(string(plan.Kind))
	switch plan.Kind {
	case sql.PlanInsert:
		label = "INSERT"
	case sql.PlanUpsert:
		label = "UPSERT"
	case sql.PlanUpdate:
		label = "UPDATE"
	case sql.PlanDelete:
		label = "DELETE"
	}
	dbName := ""
	if e.session != nil {
		dbName = e.session.CurrentDB()
	}
	explain := strings.Join(strings.Fields(plan.FormatExplain()), " ")
	summary := fmt.Sprintf("%s %s.%s: %s", label, dbName, plan.Collection, explain)

	var matched func() string
	if plan.Kind == sql.PlanUpdate || plan.Kind == sql.PlanDelete {
		matched = func() string {
			if !e.session.Connected() {
				return "(matched: unavailable (timeout))"
			}
			ctx, cancel := e.session.OpContext()
			defer cancel()
			n, err := e.session.Database().Collection(plan.Collection).CountDocuments(ctx, plan.Filter)
			if err != nil {
				return "(matched: unavailable (timeout))"
			}
			return fmt.Sprintf("(matched: %d)", n)
		}
	}
	op := WriteOp{
		Kind:           OpKindSQL,
		Name:           string(plan.Kind),
		DB:             dbName,
		Collection:     plan.Collection,
		Summary:        summary,
		Filter:         plan.Filter,
		FilterProvided: true,
		SQLDestructive: plan.Destructive,
		DryRunMatched:  matched,
	}
	return e.checkWrite(op)
}

type upsertCollection = mongosql.UpsertCollection

func executeSingleUpsert(ctx context.Context, coll upsertCollection, op sql.UpsertOp) (*mongo.UpdateResult, error) {
	return mongosql.ExecuteSingleUpsert(ctx, coll, mongosql.UpsertOp{
		Filter:    op.Filter,
		Update:    op.Update,
		InsertDoc: op.InsertDoc,
	})
}

func toMongoSQLPlan(p *sql.Plan) *mongosql.Plan {
	var upserts []mongosql.UpsertOp
	if len(p.UpsertOps) > 0 {
		upserts = make([]mongosql.UpsertOp, len(p.UpsertOps))
		for i, op := range p.UpsertOps {
			upserts[i] = mongosql.UpsertOp{
				Filter:    op.Filter,
				Update:    op.Update,
				InsertDoc: op.InsertDoc,
			}
		}
	}
	return &mongosql.Plan{
		Kind:              mongosql.PlanKind(p.Kind),
		Collection:        p.Collection,
		Filter:            p.Filter,
		Projection:        p.Projection,
		Sort:              p.Sort,
		Skip:              p.Skip,
		Limit:             p.Limit,
		Pipeline:          p.Pipeline,
		Documents:         p.Documents,
		UpsertOps:         upserts,
		Update:            p.Update,
		Columns:           p.Columns,
		EmptyAggregateRow: p.EmptyAggregateRow,
		Warnings:          p.Warnings,
		FilterFields:      p.FilterFields,
		Destructive:       p.Destructive,
	}
}

func formatSQLWriteResult(plan *sql.Plan, res *mongosql.ExecResult) bson.D {
	switch plan.Kind {
	case sql.PlanInsert:
		if len(plan.Documents) == 1 {
			var id any
			if len(res.InsertedIDs) > 0 {
				id = res.InsertedIDs[0]
			}
			return bson.D{
				{Key: "acknowledged", Value: res.Acknowledged},
				{Key: "insertedId", Value: id},
			}
		}
		ids := make(bson.D, 0, len(res.InsertedIDs))
		for i, id := range res.InsertedIDs {
			ids = append(ids, bson.E{Key: strconv.Itoa(i), Value: id})
		}
		return bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "insertedCount", Value: countVal(int64(len(res.InsertedIDs)))},
			{Key: "insertedIds", Value: ids},
		}
	case sql.PlanUpsert:
		if len(plan.UpsertOps) == 1 {
			var upsertedID any
			if res.UpsertedIDs != nil {
				upsertedID = res.UpsertedIDs[0]
			}
			return updateResultDoc(&mongo.UpdateResult{
				Acknowledged:  res.Acknowledged,
				MatchedCount:  res.MatchedCount,
				ModifiedCount: res.ModifiedCount,
				UpsertedCount: res.UpsertedCount,
				UpsertedID:    upsertedID,
			})
		}
		upsertedIDs := make(bson.D, 0, len(res.UpsertedIDs))
		idxs := make([]int64, 0, len(res.UpsertedIDs))
		for idx := range res.UpsertedIDs {
			idxs = append(idxs, idx)
		}
		sort.Slice(idxs, func(i, j int) bool { return idxs[i] < idxs[j] })
		for _, idx := range idxs {
			upsertedIDs = append(upsertedIDs, bson.E{Key: strconv.FormatInt(idx, 10), Value: res.UpsertedIDs[idx]})
		}
		return bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "matchedCount", Value: countVal(res.MatchedCount)},
			{Key: "modifiedCount", Value: countVal(res.ModifiedCount)},
			{Key: "upsertedCount", Value: countVal(res.UpsertedCount)},
			{Key: "upsertedIds", Value: upsertedIDs},
		}
	case sql.PlanUpdate:
		return updateResultDoc(&mongo.UpdateResult{
			Acknowledged:  res.Acknowledged,
			MatchedCount:  res.MatchedCount,
			ModifiedCount: res.ModifiedCount,
			UpsertedCount: res.UpsertedCount,
		})
	case sql.PlanDelete:
		return bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "deletedCount", Value: countVal(res.DeletedCount)},
		}
	default:
		return bson.D{{Key: "acknowledged", Value: res.Acknowledged}}
	}
}

type rowStreamWriter interface {
	Write(bson.D) error
	Close() error
}

func (e *Engine) writeSQLStream(sc *SQLCursor, w rowStreamWriter) error {
	defer sc.Close()
	ctx, cancel := sc.opContext()
	defer cancel()
	for {
		doc, ok, err := sc.nextDocWithCtx(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if err := w.Write(doc); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if sc.truncated {
		e.printTruncationWarning(sc.maxRows)
	}
	e.printPlanWarnings(sc.warnings)
	return nil
}

func readSQLChunk(sc *SQLCursor, chunkSize int) ([]bson.D, bool, error) {
	ctx, cancel := sc.opContext()
	defer cancel()

	chunk := make([]bson.D, 0, chunkSize)
	for len(chunk) < chunkSize {
		doc, ok, err := sc.nextDocWithCtx(ctx)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			break
		}
		chunk = append(chunk, doc)
	}
	if len(chunk) == 0 {
		return nil, false, nil
	}
	more, err := sc.hasMoreWithCtx(ctx)
	return chunk, more, err
}

func (e *Engine) streamSQLCursor(sc *SQLCursor) error {
	if e.watchCollector != nil {
		return e.captureWatchSQLCursor(sc)
	}
	if e.isSQLJSONMode() {
		canonical := e.formatter.Mode == output.ModeCanonical
		return e.writeSQLStream(sc, output.NewJSONStreamWriter(e.out, canonical))
	}

	switch sc.format {
	case "csv":
		return e.writeSQLStream(sc, output.NewCSVStreamWriter(e.out, sc.columns))
	case "tsv":
		return e.writeSQLStream(sc, output.NewTSVStreamWriter(e.out, sc.columns))
	case "markdown":
		if e.interactive && e.outFile == nil && !e.watchReplaying {
			e.closeActiveCursors()
			e.lastSQLCursor = sc
			return e.printSQLCursorPage(sc)
		}
		return e.writeSQLStream(sc, output.NewMarkdownStreamWriter(e.out, sc.columns))
	case "vertical":
		if e.interactive && e.outFile == nil && !e.watchReplaying {
			e.closeActiveCursors()
			e.lastSQLCursor = sc
			return e.printSQLCursorPage(sc)
		}
		return e.writeSQLStream(sc, output.NewVerticalStreamWriter(e.out, sc.columns))
	default:
		if e.interactive && e.outFile == nil && !e.watchReplaying {
			e.closeActiveCursors()
			e.lastSQLCursor = sc
			return e.printSQLCursorPage(sc)
		}
		defer sc.Close()
		var total int64
		chunkNum := 0
		for {
			chunk, more, err := readSQLChunk(sc, nonInteractiveTableChunkSize)
			if err != nil {
				return err
			}
			if len(chunk) == 0 {
				if chunkNum == 0 {
					fmt.Fprintln(e.out, "(0 rows)")
				}
				break
			}
			startRow := total + 1
			total += int64(len(chunk))
			chunkNum++
			if chunkNum == 1 && !more {
				fmt.Fprintln(e.out, output.FormatTable(chunk, sc.columns))
			} else {
				footer := fmt.Sprintf("(rows %d-%d)", startRow, total)
				if !more {
					footer = fmt.Sprintf("(rows %d-%d, %d total)", startRow, total, total)
				}
				fmt.Fprintln(e.out, output.FormatTableWithFooter(chunk, sc.columns, footer))
			}
			if !more {
				break
			}
		}
		if sc.truncated {
			e.printTruncationWarning(sc.maxRows)
		}
		e.printPlanWarnings(sc.warnings)
		return nil
	}
}

func (e *Engine) printSQLCursorPage(sc *SQLCursor) error {
	docs, startRow, endRow, hasMore, truncated, err := sc.NextPage()
	if err != nil {
		sc.Close()
		if e.lastSQLCursor == sc {
			e.lastSQLCursor = nil
		}
		return err
	}
	if startRow == 1 && !hasMore {
		switch sc.format {
		case "markdown":
			fmt.Fprintln(e.out, output.FormatMarkdown(docs, sc.columns))
			if len(docs) == 1 {
				fmt.Fprintln(e.out, "(1 row)")
			} else if len(docs) > 1 {
				fmt.Fprintf(e.out, "(%d rows)\n", len(docs))
			}
		case "vertical":
			fmt.Fprintln(e.out, output.FormatVertical(docs, sc.columns))
		default:
			fmt.Fprintln(e.out, output.FormatTable(docs, sc.columns))
		}
	} else {
		footer := fmt.Sprintf("(rows %d-%d)", startRow, endRow)
		if !hasMore {
			footer = fmt.Sprintf("(rows %d-%d, %d total)", startRow, endRow, endRow)
		}
		switch sc.format {
		case "markdown":
			fmt.Fprintln(e.out, output.FormatMarkdown(docs, sc.columns))
			fmt.Fprintln(e.out, footer)
		case "vertical":
			fmt.Fprintln(e.out, output.FormatVerticalWithFooter(docs, sc.columns, startRow, footer))
		default:
			fmt.Fprintln(e.out, output.FormatTableWithFooter(docs, sc.columns, footer))
		}
	}
	if hasMore {
		e.emitPlanWarnings(sc)
		fmt.Fprintln(e.out, `Type "it" for more`)
		return nil
	}
	sc.Close()
	if e.lastSQLCursor == sc {
		e.lastSQLCursor = nil
	}
	if truncated {
		e.printTruncationWarning(sc.maxRows)
	}
	e.emitPlanWarnings(sc)
	return nil
}

func (e *Engine) emitPlanWarnings(sc *SQLCursor) {
	if len(sc.warnings) > 0 {
		e.printPlanWarnings(sc.warnings)
		sc.warnings = nil
	}
}

func (e *Engine) isSQLJSONMode() bool {
	return e.formatter.Mode == output.ModeRelaxed || e.formatter.Mode == output.ModeCanonical || e.sqlFormat == "json"
}

func (e *Engine) isStructuredSQLMode() bool {
	return e.isSQLJSONMode() || e.sqlFormat == "csv" || e.sqlFormat == "tsv"
}

func (e *Engine) printSQLValue(v any) {
	if e.formatter.Mode == output.ModeRelaxed || e.formatter.Mode == output.ModeCanonical {
		e.outFormatter.Print(v)
		return
	}
	if e.sqlFormat == "json" {
		output.New(e.out, "relaxed", false).Print(v)
		return
	}
	e.outFormatter.Print(v)
}

func (e *Engine) printPlanWarnings(warnings []string) {
	if len(warnings) == 0 {
		return
	}
	w := e.out
	if e.isStructuredSQLMode() {
		w = e.errWriter()
	}
	for _, msg := range warnings {
		fmt.Fprintln(w, msg)
	}
}

func (e *Engine) printTruncationWarning(limit int64) {
	msg := fmt.Sprintf("Warning: result truncated at %d rows (use explicit LIMIT or \\limit 0 for all rows).", limit)
	w := e.out
	if e.isStructuredSQLMode() {
		w = e.errWriter()
	}
	fmt.Fprintln(w, msg)
}
