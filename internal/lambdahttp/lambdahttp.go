// Package lambdahttp lets the same http.Handler answer a Lambda function URL.
package lambdahttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// Wrap converts each function URL event to a request, and the answer back.
func Wrap(h http.Handler) func(context.Context, events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
	return func(ctx context.Context, in events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
		body := []byte(in.Body)
		if in.IsBase64Encoded {
			var err error
			if body, err = base64.StdEncoding.DecodeString(in.Body); err != nil {
				return events.LambdaFunctionURLResponse{StatusCode: http.StatusBadRequest}, nil
			}
		}
		target := in.RawPath
		if in.RawQueryString != "" {
			target += "?" + in.RawQueryString
		}
		req, err := http.NewRequestWithContext(ctx, in.RequestContext.HTTP.Method, target, bytes.NewReader(body))
		if err != nil {
			return events.LambdaFunctionURLResponse{StatusCode: http.StatusBadRequest}, nil
		}
		for k, v := range in.Headers {
			req.Header.Set(k, v)
		}
		req.Host = in.RequestContext.DomainName
		req.RemoteAddr = in.RequestContext.HTTP.SourceIP

		rec := &recorder{header: http.Header{}, status: http.StatusOK}
		h.ServeHTTP(rec, req)
		out := events.LambdaFunctionURLResponse{StatusCode: rec.status, Body: rec.body.String(), Headers: map[string]string{}}
		for k, v := range rec.header {
			out.Headers[k] = strings.Join(v, ",")
		}
		return out, nil
	}
}

// recorder keeps a text answer in memory.
type recorder struct {
	header http.Header
	body   bytes.Buffer
	status int
	wrote  bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if !r.wrote {
		r.status, r.wrote = status, true
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(b)
}
