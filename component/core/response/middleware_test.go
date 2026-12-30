package response

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type scopedEncoder struct{ DefaultEncoder }

func TestEncoderBoundToRequest(t *testing.T) {
	custom := &scopedEncoder{}
	request := httptest.NewRequest("GET", "/", nil)
	for _, enc := range []Encoder{custom, nil} {
		Middleware(enc)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if enc != nil && For(r) != enc {
				t.Fatal("request lost its encoder")
			}
			if enc == nil {
				if _, ok := For(r).(DefaultEncoder); !ok {
					t.Fatal("missing default encoder")
				}
			}
		})).ServeHTTP(httptest.NewRecorder(), request)
		if _, ok := For(request).(DefaultEncoder); !ok {
			t.Fatal("unrelated request inherited encoder")
		}
	}
}
