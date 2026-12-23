package mongosql_test

import (
	"fmt"

	"github.com/wgzhao/mongo-go/mongosql"
)

func ExampleCompile() {
	plan, err := mongosql.Compile(
		"SELECT name, age FROM users WHERE status = ? AND age >= ? ORDER BY age DESC LIMIT ?",
		"active", 21, 5,
	)
	if err != nil {
		panic(err)
	}
	fmt.Println("Kind:", plan.Kind)
	fmt.Println("Collection:", plan.Collection)
	fmt.Println("Columns:", plan.Columns)
	// Output:
	// Kind: find
	// Collection: users
	// Columns: [name age]
}

func ExampleExplain() {
	out, err := mongosql.Explain(
		"SELECT name FROM users WHERE status = $1 LIMIT $2",
		"active", 10,
	)
	if err != nil {
		panic(err)
	}
	fmt.Println(out)
	// Output:
	// db.users.find({"status":"active"}, {"_id":0,"name":1}).limit(10)
}
