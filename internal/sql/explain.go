package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// FormatExplain renders the compiled plan as a copy-pasteable mongosh command.
func (p *Plan) FormatExplain() string {
	switch p.Kind {
	case PlanFind:
		var sb strings.Builder
		filterJSON := mustExtJSON(p.Filter)
		sb.WriteString(fmt.Sprintf("db.%s.find(%s", p.Collection, filterJSON))
		if len(p.Projection) > 0 {
			sb.WriteString(", " + mustExtJSON(p.Projection))
		}
		sb.WriteString(")")
		if len(p.Sort) > 0 {
			sb.WriteString(".sort(" + mustExtJSON(p.Sort) + ")")
		}
		if p.Skip != nil {
			sb.WriteString(fmt.Sprintf(".skip(%d)", *p.Skip))
		}
		if p.Limit != nil && *p.Limit > 0 {
			sb.WriteString(fmt.Sprintf(".limit(%d)", *p.Limit))
		}
		if p.Limit != nil && *p.Limit == 0 {
			sb.WriteString(" // LIMIT 0: short-circuited to 0 rows")
		}
		return sb.String()

	case PlanInsert:
		if len(p.Documents) == 1 {
			return fmt.Sprintf("db.%s.insertOne(%s)", p.Collection, mustExtJSON(p.Documents[0]))
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("db.%s.insertMany([\n", p.Collection))
		for i, doc := range p.Documents {
			sb.WriteString("  " + mustExtJSON(doc))
			if i < len(p.Documents)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		return sb.String()

	case PlanUpsert:
		if len(p.UpsertOps) == 1 {
			op := p.UpsertOps[0]
			if len(op.InsertDoc) > 0 {
				return fmt.Sprintf("if (db.%s.updateOne(%s, %s).matchedCount === 0) { db.%s.insertOne(%s); }",
					p.Collection, mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update), p.Collection, mustExtJSON(op.InsertDoc))
			}
			return fmt.Sprintf("db.%s.updateOne(%s, %s, {\"upsert\":true})", p.Collection, mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update))
		}
		hasTwoPhase := false
		for _, op := range p.UpsertOps {
			if len(op.InsertDoc) > 0 {
				hasTwoPhase = true
				break
			}
		}
		var sb strings.Builder
		if hasTwoPhase {
			for i, op := range p.UpsertOps {
				if i > 0 {
					sb.WriteByte('\n')
				}
				if len(op.InsertDoc) > 0 {
					sb.WriteString(fmt.Sprintf("if (db.%s.updateOne(%s, %s).matchedCount === 0) { db.%s.insertOne(%s); }",
						p.Collection, mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update), p.Collection, mustExtJSON(op.InsertDoc)))
				} else {
					sb.WriteString(fmt.Sprintf("db.%s.updateOne(%s, %s, {\"upsert\":true});", p.Collection, mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update)))
				}
			}
			return sb.String()
		}
		sb.WriteString(fmt.Sprintf("db.%s.bulkWrite([\n", p.Collection))
		for i, op := range p.UpsertOps {
			sb.WriteString(fmt.Sprintf("  {\"updateOne\":{\"filter\":%s,\"update\":%s,\"upsert\":true}}", mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update)))
			if i < len(p.UpsertOps)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		return sb.String()

	case PlanUpdate:
		return fmt.Sprintf("db.%s.updateMany(%s, %s)", p.Collection, mustExtJSON(p.Filter), mustExtJSON(p.Update))

	case PlanDelete:
		return fmt.Sprintf("db.%s.deleteMany(%s)", p.Collection, mustExtJSON(p.Filter))

	default:
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("db.%s.aggregate([\n", p.Collection))
		for i, stage := range p.Pipeline {
			b, err := bson.MarshalExtJSONIndent(stage, false, false, "  ", "  ")
			if err != nil {
				sb.WriteString("  " + fmt.Sprintf("%v", stage))
			} else {
				sb.WriteString("  ")
				sb.Write(b)
			}
			if i < len(p.Pipeline)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		if p.Limit != nil && *p.Limit == 0 {
			sb.WriteString(" // LIMIT 0: short-circuited to 0 rows")
		}
		return sb.String()
	}
}

func mustExtJSONUpdate(u any) string {
	switch v := u.(type) {
	case bson.D:
		return mustExtJSON(v)
	case bson.A:
		parts := make([]string, 0, len(v))
		for _, elem := range v {
			if d, ok := elem.(bson.D); ok {
				parts = append(parts, mustExtJSON(d))
			} else {
				parts = append(parts, fmt.Sprintf("%v", elem))
			}
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		return fmt.Sprintf("%v", u)
	}
}

func mustExtJSON(doc bson.D) string {
	if len(doc) == 0 {
		return "{}"
	}
	b, err := bson.MarshalExtJSON(doc, false, false)
	if err != nil {
		return fmt.Sprintf("%v", doc)
	}
	return string(b)
}
