package sqlexec

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	isql "github.com/wgzhao/mongo-go/internal/sql"
)

var (
	// ErrReadOnly is returned when a DML write statement is executed in read-only mode.
	ErrReadOnly = errors.New("mongosql: write operation rejected in read-only mode")

	// ErrDestructiveWrite is returned when an UPDATE or DELETE without a restrictive
	// WHERE clause is executed without AllowDestructive.
	ErrDestructiveWrite = errors.New("mongosql: destructive write rejected (missing or tautological WHERE clause); pass WithAllowDestructive(true) to allow")

	// ErrNotQuery is returned when a DML statement is executed as a SELECT query.
	ErrNotQuery = errors.New("mongosql: statement is not a SELECT query; use Exec instead")

	// ErrNotDML is returned when a SELECT statement is executed as a DML write.
	ErrNotDML = errors.New("mongosql: statement is a SELECT query; use Query or OpenCursor instead")

	// ErrNilDatabase is returned when a nil *mongo.Database is supplied.
	ErrNilDatabase = errors.New("mongosql: database must not be nil")

	// ErrNilPlan is returned when a nil *Plan is supplied.
	ErrNilPlan = errors.New("mongosql: plan must not be nil")
)

// Options controls execution-time safety guardrails and query behavior.
type Options struct {
	ReadOnly         bool
	AllowDestructive bool
	MaxRows          int64
}

// ExecResult holds the outcome of a DML SQL statement.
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

// QueryCursorResult holds the opened MongoDB cursor and metadata for a SELECT plan.
type QueryCursorResult struct {
	Cursor           *mongo.Cursor // nil when short-circuited (e.g. LIMIT 0)
	EffectiveMaxRows int64
	EmptyRow         bson.D
}

// IsWritePlan reports whether plan mutates data.
func IsWritePlan(plan *isql.Plan) bool {
	if plan == nil {
		return false
	}
	switch plan.Kind {
	case isql.PlanInsert, isql.PlanUpsert, isql.PlanUpdate, isql.PlanDelete:
		return true
	default:
		return false
	}
}

// IsDestructiveWrite reports whether an UPDATE/DELETE plan operates on the whole
// collection, re-checking Filter emptiness regardless of plan.Destructive.
func IsDestructiveWrite(plan *isql.Plan) bool {
	if plan == nil {
		return false
	}
	if plan.Kind != isql.PlanUpdate && plan.Kind != isql.PlanDelete {
		return false
	}
	return plan.Destructive || len(plan.Filter) == 0
}

// OpenCursor executes a compiled SELECT plan (PlanFind or PlanAggregate) against
// db and returns the raw *mongo.Cursor along with truncation and empty-aggregate
// metadata. Both the public mongosql SDK and the CLI engine share this path.
func OpenCursor(ctx context.Context, db *mongo.Database, plan *isql.Plan, opts Options) (*QueryCursorResult, error) {
	if db == nil {
		return nil, ErrNilDatabase
	}
	if plan == nil {
		return nil, ErrNilPlan
	}
	if IsWritePlan(plan) {
		return nil, ErrNotQuery
	}
	if plan.Kind != isql.PlanFind && plan.Kind != isql.PlanAggregate {
		return nil, fmt.Errorf("mongosql: unsupported query plan kind %q", plan.Kind)
	}

	res := &QueryCursorResult{}

	// Short-circuit LIMIT 0 without hitting the server.
	if plan.Limit != nil && *plan.Limit == 0 {
		return res, nil
	}

	if plan.Limit == nil && opts.MaxRows > 0 {
		res.EffectiveMaxRows = opts.MaxRows
	}

	coll := db.Collection(plan.Collection)
	var (
		mc  *mongo.Cursor
		err error
	)

	if plan.Kind == isql.PlanFind {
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
		} else if res.EffectiveMaxRows > 0 {
			findOpts.SetLimit(res.EffectiveMaxRows + 1)
		}
		filter := plan.Filter
		if filter == nil {
			filter = bson.D{}
		}
		mc, err = coll.Find(ctx, filter, findOpts)
		if err != nil {
			return nil, err
		}
	} else {
		pipeline := plan.Pipeline
		if res.EffectiveMaxRows > 0 {
			pipeline = append(append([]bson.D(nil), plan.Pipeline...), bson.D{{Key: "$limit", Value: res.EffectiveMaxRows + 1}})
		}
		mc, err = coll.Aggregate(ctx, pipeline, options.Aggregate().SetAllowDiskUse(true))
		if err != nil {
			return nil, err
		}
		if len(plan.EmptyAggregateRow) > 0 && (plan.Skip == nil || *plan.Skip == 0) {
			res.EmptyRow = plan.EmptyAggregateRow
		}
	}

	res.Cursor = mc
	return res, nil
}

// Exec executes a compiled DML plan (INSERT, UPSERT, UPDATE, DELETE) against db,
// enforcing ReadOnly and AllowDestructive guardrails.
func Exec(ctx context.Context, db *mongo.Database, plan *isql.Plan, opts Options) (*ExecResult, error) {
	if db == nil {
		return nil, ErrNilDatabase
	}
	if plan == nil {
		return nil, ErrNilPlan
	}
	if !IsWritePlan(plan) {
		return nil, ErrNotDML
	}
	if opts.ReadOnly {
		return nil, ErrReadOnly
	}
	if IsDestructiveWrite(plan) && !opts.AllowDestructive {
		return nil, ErrDestructiveWrite
	}

	coll := db.Collection(plan.Collection)
	warnings := append([]string(nil), plan.Warnings...)

	switch plan.Kind {
	case isql.PlanInsert:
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

	case isql.PlanUpsert:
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

	case isql.PlanUpdate:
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

	case isql.PlanDelete:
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

// UpsertCollection is the minimal collection interface required by ExecuteSingleUpsert.
type UpsertCollection interface {
	UpdateOne(ctx context.Context, filter any, update any, opts ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error)
	InsertOne(ctx context.Context, document any, opts ...options.Lister[options.InsertOneOptions]) (*mongo.InsertOneResult, error)
}

// ExecuteSingleUpsert executes a single UpsertOp, performing two-phase
// UpdateOne -> InsertOne (with duplicate-key retry) when InsertDoc is set.
func ExecuteSingleUpsert(ctx context.Context, coll UpsertCollection, op isql.UpsertOp) (*mongo.UpdateResult, error) {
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
