package jsons2cel2mapd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"

	"github.com/google/cel-go/cel"
	tr "github.com/google/cel-go/common/types/ref"
)

type Mapd any

type ToMapd func(map[string]any) (any, error)

var (
	ErrNotMap             error = errors.New("not map type")
	ErrCelMapKeyNotString error = errors.New("CEL map key is not a string")
	ErrCelValueNotString  error = errors.New("CEL value is not a string")
)

type EnvOpts []cel.EnvOption

var EnvOptsEmpty EnvOpts

func (o EnvOpts) ToEnv() (CelEnv, error) {
	env, e := cel.NewEnv(o...)
	return CelEnv{Env: env}, e
}

type AstValidators []cel.ASTValidator

func (v AstValidators) ToEnvOption() cel.EnvOption {
	return cel.ASTValidators(v...)
}

type CelEnv struct{ *cel.Env }

func (r CelEnv) Compile(txt string) (CelAst, error) {
	ast, issues := r.Env.Compile(txt)
	if nil != issues && nil != issues.Err() {
		return CelAst{}, issues.Err()
	}

	return CelAst{Ast: ast}, nil
}

func (r CelEnv) CreateProgram(ast CelAst, opts ...cel.ProgramOption) (CelProgram, error) {
	prog, e := r.Env.Program(ast.Ast, opts...)
	return CelProgram{Program: prog}, e
}

type CelAst struct{ *cel.Ast }

func (a CelAst) ToChecked(env CelEnv) (CelAst, error) {
	ast, issues := env.Env.Check(a.Ast)
	if nil != issues && nil != issues.Err() {
		return CelAst{}, issues.Err()
	}

	return CelAst{Ast: ast}, nil
}

type EvalOpts []cel.EvalOption

func (o EvalOpts) ToProgramOption() cel.ProgramOption {
	return cel.EvalOptions(o...)
}

type CostLimit uint64

func (l CostLimit) ToProgramOption() cel.ProgramOption {
	return cel.CostLimit(uint64(l))
}

type CheckFrequency uint

func (f CheckFrequency) ToProgramOption() cel.ProgramOption {
	return cel.InterruptCheckFrequency(uint(f))
}

type CelProgram struct{ cel.Program }

func (p CelProgram) Eval(ctx context.Context, input any) (tr.Val, *cel.EvalDetails, error) {
	return p.Program.ContextEval(ctx, input)
}

func convertCelValueToGoNative(val tr.Val) (any, error) {
	var goValue any = val.Value()

	switch valTyped := goValue.(type) {
	case map[tr.Val]tr.Val:
		resultMap := make(map[string]any, len(valTyped))
		for keyCelVal, elemCelVal := range valTyped {
			keyStr, ok := keyCelVal.Value().(string)
			if !ok {
				return nil, ErrCelMapKeyNotString
			}
			convertedElem, err := convertCelValueToGoNative(elemCelVal)
			if err != nil {
				return nil, err
			}
			resultMap[keyStr] = convertedElem
		}
		return resultMap, nil
	case []tr.Val:
		resultList := make([]any, len(valTyped))
		for i, elemCelVal := range valTyped {
			convertedElem, err := convertCelValueToGoNative(elemCelVal)
			if err != nil {
				return nil, err
			}
			resultList[i] = convertedElem
		}
		return resultList, nil
	default:
		return goValue, nil
	}
}

type CelValue struct{ tr.Val }

func (v CelValue) ToAny() (any, error) {
	return convertCelValueToGoNative(v.Val)
}

func (v CelValue) ToMap() (map[string]any, error) {
	anyval, err := v.ToAny()
	if err != nil {
		return nil, err
	}
	m, ok := anyval.(map[string]any)
	if !ok {
		return nil, ErrNotMap
	}
	return m, nil
}

func (v CelValue) ToString() (string, error) {
	s, ok := v.Val.Value().(string)
	if !ok {
		return "", ErrCelValueNotString
	}
	return s, nil
}

type JsonLine = []byte

type JsonLines iter.Seq[JsonLine]

func (l JsonLines) ToMap() iter.Seq2[map[string]any, error] {
	return func(yield func(map[string]any, error) bool) {
		buf := map[string]any{}
		for line := range l {
			clear(buf)
			e := json.Unmarshal(line, &buf)
			if !yield(buf, e) {
				return
			}
		}
	}
}

type JsonReader struct{ io.Reader }

func (r JsonReader) ToMaps() iter.Seq2[map[string]any, error] {
	return func(yield func(map[string]any, error) bool) {
		var br io.Reader = bufio.NewReader(r.Reader)
		var dec *json.Decoder = json.NewDecoder(br)

		buf := map[string]any{}
		for {
			clear(buf)

			e := dec.Decode(&buf)
			if io.EOF == e {
				return
			}

			if !yield(buf, e) {
				return
			}
		}
	}
}

type JsonMaps iter.Seq2[map[string]any, error]

func (m JsonMaps) ToMapd(ctx context.Context, prog CelProgram) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		buf := map[string]any{}
		for jsonMap, err := range m {
			if nil != err {
				yield(nil, err)
				return
			}

			clear(buf)
			buf["item"] = jsonMap

			out, _, err := prog.Eval(ctx, buf)
			if nil != err {
				yield(nil, err)
				return
			}

			var val CelValue = CelValue{Val: out}
			anyVal, err := val.ToAny()
			if err != nil {
				yield(nil, err)
				return
			}

			if !yield(anyVal, nil) {
				return
			}
		}
	}
}

type JsonWriter struct{ io.Writer }

func (w JsonWriter) WriteAll(ctx context.Context, data iter.Seq2[any, error]) (err error) {
	var bufWriter *bufio.Writer = bufio.NewWriter(w.Writer)
	var enc *json.Encoder = json.NewEncoder(bufWriter)

	for dataItem, loopErr := range data {
		if loopErr != nil {
			return loopErr
		}

		err = enc.Encode(dataItem)
		if err != nil {
			return err
		}
	}

	return bufWriter.Flush()
}
