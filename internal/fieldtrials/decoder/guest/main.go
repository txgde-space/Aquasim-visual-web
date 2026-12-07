//go:build wasip1

// The guest receives only standard input/output and a bounded linear memory.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"

	"aquasim-standalone/internal/fieldtrials/decoder"
	"github.com/dop251/goja"
)

// Serialize one primitive at a time into the guest's bounded output writer.
// Never stringify the complete user-controlled object graph.
const wrap = `(decode, buffer, stringify, emit) => {
	if (typeof decode !== "function") throw Error("需要定义 decode(bytes)");
	if (buffer === null) return;
	const value = decode(new Uint8Array(buffer));
	if (!value || typeof value !== "object") throw Error("适配器应返回对象");
	if (value.reports !== undefined) {
		if (!Array.isArray(value.reports)) throw Error("reports 应为数组");
		for (const r of value.reports)
			if (!r || !Number.isFinite(r.x) || !Number.isFinite(r.y)) throw Error("位置报告缺少有效坐标");
	}
	function primitive(v) {
		if (typeof v === "string" && v.length > 262144) throw Error("适配器返回值过大");
		emit(stringify(v));
	}
	function write(v, depth) {
		if (depth > 64) throw Error("适配器结果嵌套过深或存在循环引用");
		if (v === null || typeof v !== "object") { primitive(v); return; }
		if (Array.isArray(v)) {
			emit("[");
			for (let i=0; i<v.length; i++) {
				if (i) emit(",");
				const item=v[i];
				write(item === undefined || typeof item === "function" || typeof item === "symbol" ? null : item, depth+1);
			}
			emit("]");
			return;
		}
		emit("{");
		let first=true;
		for (const key of Object.keys(v)) {
			const item=v[key];
			if (item === undefined || typeof item === "function" || typeof item === "symbol") continue;
			if (!first) emit(",");
			first=false;
			primitive(key); emit(":"); write(item,depth+1);
		}
		emit("}");
	}
	write(value,0);
}`

func main() {
	debug.SetMemoryLimit(64 << 20)
	in := json.NewDecoder(bufio.NewReader(os.Stdin))
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	wrapper := goja.MustCompile("adapter-result", wrap, true)
	var program *goja.Program
	for {
		var req decoder.Request
		if err := in.Decode(&req); err != nil {
			return
		}
		var err error
		if req.Source != "" {
			program, err = goja.Compile(req.ID+".adapter.js", req.Source+"\n;decode", true)
		}
		var reply decoder.Reply
		if err == nil && program != nil {
			reply.Value, err = evaluate(wrapper, program, req)
		} else if err == nil {
			err = fmt.Errorf("适配器未加载")
		}
		if err != nil {
			msg := err.Error()
			if len(msg) > 4096 {
				msg = msg[:4096]
			}
			reply.Error = msg
		}
		if out.Encode(reply) != nil {
			return
		}
	}
}

func evaluate(wrapper, program *goja.Program, req decoder.Request) (json.RawMessage, error) {
	vm := goja.New()
	vm.SetMaxCallStackSize(256)
	stringify := vm.Get("JSON").ToObject(vm).Get("stringify")
	w, err := vm.RunProgram(wrapper)
	if err != nil {
		return nil, err
	}
	fn, _ := goja.AssertFunction(w)
	d, err := vm.RunProgram(program)
	if err != nil {
		return nil, err
	}
	var frame goja.Value = goja.Null()
	if !req.Check {
		frame = vm.ToValue(vm.NewArrayBuffer(req.Frame))
	}
	var output decoder.ResultBuffer
	emit := func(call goja.FunctionCall) goja.Value {
		piece, ok := call.Argument(0).(goja.String)
		if !ok || piece.Length() > output.Remaining() {
			panic(vm.NewTypeError("适配器返回值超过 256 KiB"))
		}
		if !output.Append(piece.String()) {
			panic(vm.NewTypeError("适配器返回值超过 256 KiB"))
		}
		return goja.Undefined()
	}
	_, err = fn(goja.Undefined(), d, frame, stringify, vm.ToValue(emit))
	if err != nil || req.Check {
		return nil, err
	}
	if !json.Valid(output.Bytes()) {
		return nil, fmt.Errorf("适配器未返回有效 JSON")
	}
	return json.RawMessage(output.Bytes()), nil
}
