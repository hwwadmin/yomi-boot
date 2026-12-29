package response

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

type scopedEncoder struct{ DefaultEncoder }

func TestEncoderBoundToRequest(t *testing.T) {
	custom := &scopedEncoder{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	Middleware(custom)(c)
	if For(c) != custom {
		t.Fatal("request lost its encoder")
	}
	other, _ := gin.CreateTestContext(httptest.NewRecorder())
	if _, ok := For(other).(DefaultEncoder); !ok {
		t.Fatal("unrelated request inherited encoder")
	}
	Middleware(nil)(other)
	if _, ok := For(other).(DefaultEncoder); !ok {
		t.Fatal("missing default encoder")
	}
}
