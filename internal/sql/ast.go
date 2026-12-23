package sql

// Statement is the interface implemented by all top-level SQL AST statements.
type Statement interface {
	stmtNode()
	IsExplain() bool
	IsExplainAnalyze() bool
}

// CTEDef represents a single `name AS (SELECT ...)` entry in a WITH clause.
type CTEDef struct {
	Name  string
	Query *SelectStmt
}

// SelectStmt represents a parsed SELECT query (optionally prefixed with EXPLAIN or WITH).
type SelectStmt struct {
	Explain  bool
	Analyze  bool
	CTEs     []CTEDef
	Distinct bool
	Columns  []SelectItem
	From     TableRef
	Joins    []JoinClause
	Where    Expr
	GroupBy  []Expr
	Having   Expr
	OrderBy     []OrderItem
	Limit       *int64
	Offset      *int64
	LimitParam  *ParamExpr
	OffsetParam *ParamExpr
}

func (*SelectStmt) stmtNode()                {}
func (s *SelectStmt) IsExplain() bool        { return s.Explain }
func (s *SelectStmt) IsExplainAnalyze() bool { return s.Analyze }

// OnConflictClause represents `ON CONFLICT [(col1, ...)] DO NOTHING | DO UPDATE SET ...`.
type OnConflictClause struct {
	TargetColumns []string
	DoNothing     bool
	Assignments   []Assignment
}

// InsertStmt represents `INSERT INTO <coll> (col1, ...) VALUES (...), (...) [ON CONFLICT ...]`.
type InsertStmt struct {
	Explain    bool
	Analyze    bool
	Collection string
	Columns    []string
	Rows       [][]Expr
	OnConflict *OnConflictClause
}

func (*InsertStmt) stmtNode()                {}
func (s *InsertStmt) IsExplain() bool        { return s.Explain }
func (s *InsertStmt) IsExplainAnalyze() bool { return s.Analyze }

// Assignment represents a single `field = expr` clause in UPDATE SET.
type Assignment struct {
	Field string
	Value Expr
}

// UpdateStmt represents `UPDATE <coll> SET k1 = v1, ... [WHERE <expr>]`.
type UpdateStmt struct {
	Explain     bool
	Analyze     bool
	Collection  string
	Assignments []Assignment
	Where       Expr
}

func (*UpdateStmt) stmtNode()                {}
func (s *UpdateStmt) IsExplain() bool        { return s.Explain }
func (s *UpdateStmt) IsExplainAnalyze() bool { return s.Analyze }

// DeleteStmt represents `DELETE FROM <coll> [WHERE <expr>]`.
type DeleteStmt struct {
	Explain    bool
	Analyze    bool
	Collection string
	Where      Expr
}

func (*DeleteStmt) stmtNode()                {}
func (s *DeleteStmt) IsExplain() bool        { return s.Explain }
func (s *DeleteStmt) IsExplainAnalyze() bool { return s.Analyze }

// TableRef represents a collection, CTE, or derived-table subquery reference with an optional alias.
type TableRef struct {
	Name     string
	Alias    string
	Subquery *SelectStmt // non-nil for derived tables: FROM/JOIN (SELECT ...) [AS] alias
	Pos      int         // byte offset of the table name or opening parenthesis in the statement source
}

// EffectiveName returns the alias if present, otherwise the table name.
func (t TableRef) EffectiveName() string {
	if t.Alias != "" {
		return t.Alias
	}
	return t.Name
}

// JoinType distinguishes INNER JOIN and LEFT JOIN.
type JoinType string

const (
	JoinInner JoinType = "INNER"
	JoinLeft  JoinType = "LEFT"
)

// UnnestClause represents an array unwind source such as:
//
//	FROM orders o, UNNEST(o.items) AS item
//	FROM orders o LEFT JOIN UNNEST(o.tags) AS tag
//	FROM orders o CROSS JOIN UNNEST(o.tags) WITH ORDINALITY AS t(tag, pos)
//	FROM orders o, UNNEST(o.tags) AS tag WITH OFFSET AS pos
type UnnestClause struct {
	Expr               Expr   // array field or expression
	Alias              string // output field name for each unwound element
	TableAlias         string // optional table alias from `AS t(tag)`
	OrdinalityAlias    string // optional index field name
	OrdinalityOneBased bool   // true for WITH ORDINALITY (1-based), false for WITH OFFSET (0-based)
}

// JoinClause represents an INNER JOIN, LEFT [OUTER] JOIN, or UNNEST array unwind clause.
type JoinClause struct {
	Type       JoinType
	Table      TableRef
	LeftField  string
	RightField string
	Unnest     *UnnestClause // non-nil for UNNEST clauses
}

// SelectItem represents a single projection element in SELECT.
type SelectItem struct {
	Star  bool
	Expr  Expr
	Alias string
}

// OrderItem represents an ORDER BY item.
type OrderItem struct {
	Expr Expr
	Desc bool
}

// Expr is the interface implemented by all SQL expression AST nodes.
type Expr interface {
	exprNode()
}

// IdentExpr represents a field reference (possibly dotted, e.g. "u.address.city").
type IdentExpr struct {
	Name string
}

func (*IdentExpr) exprNode() {}

// LiteralExpr represents a constant literal (string, int64, float64, bool, BSON scalar, or nil for NULL).
type LiteralExpr struct {
	Value any
}

func (*LiteralExpr) exprNode() {}

// ParamExpr represents a query parameter placeholder (? or $1, $2, ...).
type ParamExpr struct {
	Index int    // 1-based parameter index
	Raw   string // "?" or "$1"
}

func (*ParamExpr) exprNode() {}

// FuncExpr represents an aggregate or scalar function call such as COUNT(*), SUM(amount),
// LOWER(name), SUBSTR(name, 1, 3), or DATE_TRUNC('month', createdAt).
type FuncExpr struct {
	Name     string // normalized uppercase, e.g. COUNT, SUM, LOWER, DATE_TRUNC
	Star     bool
	Distinct bool
	Arg      Expr   // first argument (kept for single-arg convenience)
	Args     []Expr // all arguments in call order
}

func (*FuncExpr) exprNode() {}

// CaseWhen represents a single `WHEN <cond> THEN <then>` branch of a CASE expression.
type CaseWhen struct {
	Cond Expr
	Then Expr
}

// CaseExpr represents both searched (`CASE WHEN cond THEN val ... END`)
// and simple (`CASE operand WHEN val THEN res ... END`) SQL CASE expressions.
type CaseExpr struct {
	Operand Expr // nil for searched CASE
	Whens   []CaseWhen
	Else    Expr // nil if ELSE omitted (evaluates to NULL)
}

func (*CaseExpr) exprNode() {}

// ArithExpr represents a binary arithmetic expression (`+`, `-`, `*`, `/`, `%`).
type ArithExpr struct {
	Op    string // +, -, *, /, %
	Left  Expr
	Right Expr
}

func (*ArithExpr) exprNode() {}

// BinaryExpr represents a binary logical or comparison operation.
type BinaryExpr struct {
	Op     string // AND, OR, =, !=, <, <=, >, >=, LIKE, ILIKE, NOT LIKE, NOT ILIKE
	Left   Expr
	Right  Expr
	Escape string // optional single-character ESCAPE for LIKE/ILIKE (empty when omitted)
}

func (*BinaryExpr) exprNode() {}

// UnaryExpr represents a prefix unary operator such as NOT.
type UnaryExpr struct {
	Op   string // NOT
	Expr Expr
}

func (*UnaryExpr) exprNode() {}

// InExpr represents `expr [NOT] IN (v1, v2, ...)`.
type InExpr struct {
	Expr   Expr
	Values []Expr
	Not    bool
}

func (*InExpr) exprNode() {}

// InSubqueryExpr represents `expr [NOT] IN (SELECT ...)`.
type InSubqueryExpr struct {
	Expr     Expr
	Subquery *SelectStmt
	Not      bool
}

func (*InSubqueryExpr) exprNode() {}

// BetweenExpr represents `expr [NOT] BETWEEN low AND high`.
type BetweenExpr struct {
	Expr Expr
	Low  Expr
	High Expr
	Not  bool
}

func (*BetweenExpr) exprNode() {}

// IsNullExpr represents `expr IS [NOT] NULL`.
type IsNullExpr struct {
	Expr Expr
	Not  bool
}

func (*IsNullExpr) exprNode() {}
