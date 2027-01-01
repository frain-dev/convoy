package transform

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/console"
	"github.com/dop251/goja_nodejs/require"
)

var ErrFunctionNotFound = errors.New("the transform function is not found, please define it or rename the existing function")
var ErrMaxExecutionTimeElapsed = errors.New("script execution time elapsed 10 seconds")

type Transformer struct {
	rt       *goja.Runtime
	deadline time.Duration
}

func NewTransformer() *Transformer {
	r := goja.New()
	r.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	return &Transformer{rt: r, deadline: deadline}
}

func (t *Transformer) executionDeadline() time.Duration {
	if t.deadline > 0 {
		return t.deadline
	}
	return deadline
}

const url = "https://underscorejs.org/underscore-min.js"
const deadline = time.Second * 10

func closeWithError(closer io.Closer) {
	err := closer.Close()
	if err != nil {
		fmt.Printf("%v, an error occurred while closing the client", err)
	}
}

// TransformUsingUnderscoreJs downloads the underscore js library and then mutates the payload by the passed function.
// The output of TransformUsingUnderscoreJs should be idempotent
func (t *Transformer) TransformUsingUnderscoreJs(function string, payload interface{}) (interface{}, []string, error) {
	res, err := http.Get(url)
	if err != nil {
		return nil, []string{}, err
	}
	defer closeWithError(res.Body)

	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, []string{}, err
	}

	timer := time.AfterFunc(t.executionDeadline(), func() {
		t.rt.Interrupt(ErrMaxExecutionTimeElapsed)
	})

	_, err = t.rt.RunString(string(data))
	timer.Stop()
	if err != nil {
		return nil, []string{}, err
	}

	return t.Transform(function, payload)
}

func (t *Transformer) RunStringUnsafe(function string, payload interface{}) (interface{}, []string, error) {
	enableRuntime(t.rt)

	printer := NewBufferPrinter()
	require.RegisterCoreModule(console.ModuleName,
		console.RequireWithPrinter(printer))

	console.Enable(t.rt)

	err := t.rt.Set("payload", payload)
	if err != nil {
		return nil, []string{}, err
	}

	timer := time.AfterFunc(t.executionDeadline(), func() {
		t.rt.Interrupt(ErrMaxExecutionTimeElapsed)
	})
	defer timer.Stop()

	value, err := t.rt.RunString(function)
	if err != nil {
		return nil, []string{}, err
	}

	l := len(printer.Format())

	return value, printer.Format()[:l-1], err
}

// Transform mutates the payload by the passed function
// The output of Transform should be idempotent
func (t *Transformer) Transform(function string, payload interface{}) (interface{}, []string, error) {
	enableRuntime(t.rt)

	printer := NewBufferPrinter()
	require.RegisterCoreModule(console.ModuleName,
		console.RequireWithPrinter(printer))

	console.Enable(t.rt)

	compileTimer := time.AfterFunc(t.executionDeadline(), func() {
		t.rt.Interrupt(ErrMaxExecutionTimeElapsed)
	})

	_, err := t.rt.RunString(function)
	compileTimer.Stop()
	if err != nil {
		return nil, []string{}, err
	}

	f := t.rt.Get("transform")
	if f == nil {
		return nil, []string{}, ErrFunctionNotFound
	}

	var transform func(interface{}) (interface{}, error)
	err = t.rt.ExportTo(f, &transform)
	if err != nil {
		return nil, []string{}, err
	}

	execTimer := time.AfterFunc(t.executionDeadline(), func() {
		t.rt.Interrupt(ErrMaxExecutionTimeElapsed)
	})
	defer execTimer.Stop()

	value, err := transform(payload)
	if err != nil {
		return nil, []string{}, err
	}

	l := len(printer.Format())

	return value, printer.Format()[:l-1], err
}

func enableRuntime(rt *goja.Runtime) {
	require.NewRegistryWithLoader(noopSourceLoader).Enable(rt)
}

func noopSourceLoader(string) ([]byte, error) {
	return nil, require.ModuleFileDoesNotExistError
}
