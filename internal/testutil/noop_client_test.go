package testutil_test

import (
	"reflect"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
)

// Handlers dereference what a successful call returns, so a nil pointer with a
// nil error panics them.
func TestNoopClient_ReturnsNoNilPointerWithoutAnError(t *testing.T) {
	client := reflect.ValueOf(testutil.NoopClient{})

	for i := range client.NumMethod() {
		method := client.Method(i)

		args := make([]reflect.Value, method.Type().NumIn())
		for in := range args {
			args[in] = reflect.Zero(method.Type().In(in))
		}

		for _, out := range method.Call(args) {
			if out.Kind() == reflect.Pointer && out.IsNil() {
				t.Errorf("%s returns a nil %s", client.Type().Method(i).Name, out.Type())
			}
		}
	}
}
