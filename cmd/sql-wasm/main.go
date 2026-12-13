//go:build js && wasm

package main

import "syscall/js"

func main() {
	js.Global().Set("mongoGoExplain", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 {
			return explainSQL("")
		}
		return explainSQL(args[0].String())
	}))
	js.Global().Set("__mongoGoWasmReady", true)
	if cb := js.Global().Get("__onMongoGoWasmReady"); cb.Type() == js.TypeFunction {
		cb.Invoke()
	}
	select {}
}
