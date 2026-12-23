package mongosql

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// QueryResult holds the materialized result of a read-only SELECT SQL query.
type QueryResult struct {
	Columns   []string // Explicit projection column order (empty for SELECT *)
	Rows      []bson.D // Returned documents
	Truncated bool     // True if additional rows existed beyond WithMaxRows
	Warnings  []string // Non-fatal compiler advisories
}

// ExecResult holds the outcome of a DML SQL statement (INSERT, UPSERT, UPDATE, DELETE).
type ExecResult struct {
	Acknowledged  bool
	MatchedCount  int64
	ModifiedCount int64
	DeletedCount  int64
	UpsertedCount int64
	InsertedIDs   []any
	UpsertedIDs   map[int64]any
	Warnings      []string
}

// Query compiles and executes a read-only SELECT SQL statement against db.
func Query(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*QueryResult, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return QueryPlan(ctx, db, plan, opts...)
}

// OpenCursor compiles and executes a read-only SELECT SQL statement, returning
// a streaming Cursor. Callers must call Close on the returned cursor.
func OpenCursor(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*Cursor, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return OpenPlanCursor(ctx, db, plan, opts...)
}

// Exec compiles and executes a DML SQL statement (INSERT, UPSERT, UPDATE, DELETE)
// against db, enforcing execution safety guardrails.
func Exec(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*ExecResult, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return ExecPlan(ctx, db, plan, opts...)
}

// QueryPlan executes a pre-compiled SELECT Plan and materializes all rows into a QueryResult.
func QueryPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*QueryResult, error) {
	return queryPlan(ctx, db, plan, applyOptions(execOptions{}, opts))
}

// OpenPlanCursor executes a pre-compiled SELECT Plan and returns a streaming Cursor.
func OpenPlanCursor(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*Cursor, error) {
	return openPlanCursor(ctx, db, plan, applyOptions(execOptions{}, opts))
}

// ExecPlan executes a pre-compiled DML Plan against db, enforcing safety guardrails.
func ExecPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*ExecResult, error) {
	return execPlan(ctx, db, plan, applyOptions(execOptions{}, opts))
}

func queryPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts execOptions) (*QueryResult, error) {
	cur, err := openPlanCursor(ctx, db, plan, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)

	rows := make([]bson.D, 0)
	for cur.Next(ctx) {
		rows = append(rows, cur.Doc())
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return &QueryResult{
		Columns:   cur.Columns(),
		Rows:      rows,
		Truncated: cur.Truncated(),
		Warnings:  cur.Warnings(),
	}, nil
}

func execPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts execOptions) (*ExecResult, error) {
	if db == nil {
		return nil, ErrNilDatabase
	}
	if plan == nil {
		return nil, ErrNilPlan
	}
	if !plan.IsWrite() {
		return nil, ErrNotDML
	}
	if opts.readOnly {
		return nil, ErrReadOnly
	}
	if plan.Destructive && !opts.allowDestructive {
		return nil, ErrDestructiveWrite
	}

	coll := db.Collection(plan.Collection)
	warnings := append([]string(nil), plan.Warnings...)

	switch plan.Kind {
	case PlanInsert:
		if len(plan.Documents) == 1 {
			res, err := coll.InsertOne(ctx, plan.Documents[0])
			if err != nil {
				return nil, err
			}
			return &ExecResult{
				Acknowledged: res.Acknowledged,
				InsertedIDs:  []any{res.InsertedID},
				Warnings:     warnings,
			}, nil
		}
		inputs := make([]any, len(plan.Documents))
		for i, d := range plan.Documents {
			inputs[i] = d
		}
		res, err := coll.InsertMany(ctx, inputs)
		if err != nil {
			return nil, err
		}
		return &ExecResult{
			Acknowledged: res.Acknowledged,
			InsertedIDs:  res.InsertedIDs,
			Warnings:     warnings,
		}, nil

	case PlanUpsert:
		if len(plan.UpsertOps) == 1 {
			res, err := ExecuteSingleUpsert(ctx, coll, plan.UpsertOps[0])
			if err != nil {
				return nil, err
			}
			out := &ExecResult{
				Acknowledged:  res.Acknowledged,
				MatchedCount:  res.MatchedCount,
				ModifiedCount: res.ModifiedCount,
				UpsertedCount: res.UpsertedCount,
				Warnings:      warnings,
			}
			if res.UpsertedID != nil {
				out.UpsertedIDs = map[int64]any{0: res.UpsertedID}
			}
			return out, nil
		}

		hasTwoPhase := false
		for _, op := range plan.UpsertOps {
			if len(op.InsertDoc) > 0 {
				hasTwoPhase = true
				break
			}
		}
		if hasTwoPhase {
			out := &ExecResult{
				Acknowledged: true,
				Warnings:     warnings,
			}
			for i, op := range plan.UpsertOps {
				res, err := ExecuteSingleUpsert(ctx, coll, op)
				if err != nil {
					return nil, err
				}
				out.MatchedCount += res.MatchedCount
				out.ModifiedCount += res.ModifiedCount
				out.UpsertedCount += res.UpsertedCount
				if res.UpsertedID != nil {
					if out.UpsertedIDs == nil {
						out.UpsertedIDs = make(map[int64]any)
					}
					out.UpsertedIDs[int64(i)] = res.UpsertedID
				}
			}
			return out, nil
		}

		models := make([]mongo.WriteModel, 0, len(plan.UpsertOps))
		for _, op := range plan.UpsertOps {
			models = append(models, mongo.NewUpdateOneModel().SetFilter(op.Filter).SetUpdate(op.Update).SetUpsert(true))
		}
		res, err := coll.BulkWrite(ctx, models)
		if err != nil {
			return nil, err
		}
		return &ExecResult{
			Acknowledged:  res.Acknowledged,
			MatchedCount:  res.MatchedCount,
			ModifiedCount: res.ModifiedCount,
			UpsertedCount: res.UpsertedCount,
			UpsertedIDs:   res.UpsertedIDs,
			Warnings:      warnings,
		}, nil

	case PlanUpdate:
		filter := plan.Filter
		if filter == nil {
			filter = bson.D{}
		}
		res, err := coll.UpdateMany(ctx, filter, plan.Update)
		if err != nil {
			return nil, err
		}
		return &ExecResult{
			Acknowledged:  res.Acknowledged,
			MatchedCount:  res.MatchedCount,
			ModifiedCount: res.ModifiedCount,
			UpsertedCount: res.UpsertedCount,
			Warnings:      warnings,
		}, nil

	case PlanDelete:
		filter := plan.Filter
		if filter == nil {
			filter = bson.D{}
		}
		res, err := coll.DeleteMany(ctx, filter)
		if err != nil {
			return nil, err
		}
		return &ExecResult{
			Acknowledged: res.Acknowledged,
			DeletedCount: res.DeletedCount,
			Warnings:     warnings,
		}, nil

	default:
		return nil, fmt.Errorf("mongosql: unsupported write plan kind %q", plan.Kind)
	}
}

// UpsertCollection is the minimal MongoDB collection interface required by
// ExecuteSingleUpsert. *mongo.Collection satisfies this interface.
type UpsertCollection interface {
	UpdateOne(ctx context.Context, filter any, update any, opts ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error)
	InsertOne(ctx context.Context, document any, opts ...options.Lister[options.InsertOneOptions]) (*mongo.InsertOneResult, error)
}

// ExecuteSingleUpsert executes a single UpsertOp, performing two-phase
// UpdateOne -> InsertOne (with duplicate-key retry) when InsertDoc is set.
func ExecuteSingleUpsert(ctx context.Context, coll UpsertCollection, op UpsertOp) (*mongo.UpdateResult, error) {
	if len(op.InsertDoc) == 0 {
		return coll.UpdateOne(ctx, op.Filter, op.Update, options.UpdateOne().SetUpsert(true))
	}
	res, err := coll.UpdateOne(ctx, op.Filter, op.Update)
	if err != nil {
		return nil, err
	}
	if res.MatchedCount > 0 {
		return res, nil
	}
	insRes, err := coll.InsertOne(ctx, op.InsertDoc)
	if err == nil {
		return &mongo.UpdateResult{
			Acknowledged:  insRes.Acknowledged,
			UpsertedCount: 1,
			UpsertedID:    insRes.InsertedID,
		}, nil
	}
	if mongo.IsDuplicateKeyError(err) {
		dupErr := err
		retryRes, retryErr := coll.UpdateOne(ctx, op.Filter, op.Update)
		if retryErr != nil {
			return nil, retryErr
		}
		if retryRes != nil && retryRes.MatchedCount > 0 {
			return retryRes, nil
		}
		return nil, dupErr
	}
	return nil, err
}
