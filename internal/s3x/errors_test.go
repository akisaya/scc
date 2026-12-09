package s3x

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/akisaya/scc/internal/config"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "net/http: timeout awaiting response headers" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestHint(t *testing.T) {
	api := func(code string) error {
		return &smithy.OperationError{ServiceID: "S3", OperationName: "ListObjectsV2", Err: &smithy.GenericAPIError{Code: code, Message: "m"}}
	}
	send := func(err error) error {
		return &smithy.OperationError{ServiceID: "S3", OperationName: "ListObjectsV2", Err: &url.Error{Op: "Get", URL: "https://s3.example", Err: err}}
	}
	cases := []struct {
		err  error
		want string
	}{
		{api("SignatureDoesNotMatch"), "secret key is wrong"},
		{api("InvalidAccessKeyId"), "does not exist on the endpoint"},
		{api("RequestTimeTooSkewed"), "clock differs"},
		{api("AccessDenied"), "not allowed"},
		{api("Forbidden"), "not allowed"},
		{api("BucketNotEmpty"), "not empty"},
		{api("NoSuchBucket"), "no such bucket"},
		{api("NoSuchKey"), "no object has this key"},
		{api("InvalidBucketName"), "3-63 characters"},
		{api("EntityTooLarge"), "larger than the service accepts"},
		{fmt.Errorf("deleted 2 object(s) before error: %w", api("AccessDenied")), "not allowed"},
		{send(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), "TLS certificate"},
		{send(&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}), "cannot reach the endpoint"},
		{send(&net.DNSError{Err: "no such host", Name: "s3.example"}), "cannot reach the endpoint"},
		{send(timeoutError{}), "did not answer in time"},
		// The message also holds what the user typed; only the error's type counts.
		{fmt.Errorf("path %q does not exist", "minio:/logs/timeout.txt"), ""},
		{fmt.Errorf("path %q does not exist", "minio:/certs/certificate.pem"), ""},
		{fmt.Errorf("path %q does not exist", "minio:/AccessDenied/dial tcp"), ""},
		{api("SomethingElse"), ""},
		{errors.New("random"), ""},
		{nil, ""},
	}
	for _, tc := range cases {
		got := Hint(tc.err)
		if tc.want == "" {
			if got != "" {
				t.Errorf("Hint(%v) = %q, want none", tc.err, got)
			}
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("Hint(%v) = %q, want it to mention %q", tc.err, got, tc.want)
		}
	}
}

func TestDescribeShortensServiceErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-amz-request-id", "REQ123")
		w.Header().Set("x-amz-id-2", "HOSTID-THAT-NOBODY-READS")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
	}))
	defer srv.Close()
	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(context.Background(), "b", "missing.txt")
	if err == nil {
		t.Fatal("want an error")
	}
	got := Describe(fmt.Errorf("download failed: %w", err))
	want := "download failed: GetObject: NoSuchKey: The specified key does not exist. (HTTP 404, request ID REQ123)"
	if got != want {
		t.Errorf("Describe = %q\nwant       %q", got, want)
	}
	if plain := errors.New("plain"); Describe(plain) != "plain" {
		t.Errorf("Describe(plain) = %q", Describe(plain))
	}
}
