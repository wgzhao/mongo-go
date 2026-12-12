package sql

// SelectStmt represents a parsed SELECT query (optionally prefixed with EXPLAIN).
type SelectStmt struct {
	Explain  bool
	Distinct bool
	Columns  []SelectItem
	From     TableRef
	Joins    []JoinClause
	Where    Expr
	GroupBy  []string
	Having   Expr
	OrderBy  []OrderItem
	Limit    *int64
	Offset   *int64
}

// TableRef represents a collection reference with an optional alias.
type TableRef struct {
	Name  string
	Alias string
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

// JoinClause represents an INNER JOIN or LEFT [OUTER] JOIN ... ON left = right.
type JoinClause struct {
	Type       JoinType
	Table      TableRef
	LeftField  string
	RightField string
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

// LiteralExpr represents a constant literal (string, int64, float64, bool, or nil for NULL).
type LiteralExpr struct {
	Value any
}

func (*LiteralExpr) exprNode() {}

// FuncExpr represents an aggregate or scalar function call such as COUNT(*), SUM(amount).
type FuncExpr struct {
	Name     string // normalized uppercase, e.g. COUNT, SUM, AVG, MIN, MAX
	Star     bool
	Distinct bool
	Arg      Expr
}

func (*FuncExpr) exprNode() {}

// BinaryExpr represents a binary logical or comparison operation.
type BinaryExpr struct {
	Op    string // AND, OR, =, !=, <, <=, >, >=, LIKE, ILIKE, NOT LIKE, NOT ILIKE
	Left  Expr
	Right Expr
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
