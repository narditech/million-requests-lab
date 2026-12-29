package lambdahttp

import (
	"encoding/base64"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

func TestWrap(t *testing.T) {
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen", r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write(b)
	}))
	in := events.LambdaFunctionURLRequest{RawPath: "/v1/events", RawQueryString: "a=1", Headers: map[string]string{"authorization": "Bearer x"}}
	in.RequestContext.HTTP.Method = http.MethodPost
	for _, encoded := range []bool{false, true} {
		in.Body, in.IsBase64Encoded = "hello", encoded
		if encoded {
			in.Body = base64.StdEncoding.EncodeToString([]byte("hello"))
		}
		out, err := h(t.Context(), in)
		if err != nil || out.StatusCode != 202 || out.Body != "hello" || out.Headers["X-Seen"] != "POST /v1/events?a=1 Bearer x" {
			t.Errorf("base64 %v: got %+v, %v", encoded, out, err)
		}
	}
	in.Body, in.IsBase64Encoded = "%%%", true
	if out, _ := h(t.Context(), in); out.StatusCode != http.StatusBadRequest {
		t.Errorf("bad base64: status %d", out.StatusCode)
	}
}
