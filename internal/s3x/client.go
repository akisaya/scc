package s3x

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/akisaya/scc/internal/config"
)

type Client struct {
	*s3.Client
	Acct config.Account

	// serverSideHTTP serves the requests whose answer may only start once the
	// service has done the work; nil when it would match the default client.
	serverSideHTTP *http.Client
}

func Open(a config.Account) (*Client, error) {
	if a.AccessKey == "" || a.SecretKey == "" {
		return nil, fmt.Errorf("account %q: access_key/secret_key is empty", a.Name)
	}
	region := a.Region
	if region == "" {
		region = "us-east-1"
	}
	timeout, err := responseTimeout()
	if err != nil {
		return nil, err
	}
	opts := s3.Options{
		Region:       region,
		Credentials:  credentials.NewStaticCredentialsProvider(a.AccessKey, a.SecretKey, ""),
		UsePathStyle: a.PathStyle,
		// R2/B2 reject the new default flexible checksums on some operations.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		HTTPClient:                 httpClient(timeout),
	}
	if a.Endpoint != "" {
		opts.BaseEndpoint = aws.String(a.Endpoint)
	}
	c := &Client{Client: s3.New(opts), Acct: a}
	if slow := serverSideTimeout(timeout); slow != timeout {
		c.serverSideHTTP = httpClient(slow)
	}
	return c, nil
}

// The SDK's HTTP client bounds connecting and the TLS handshake but not the
// wait for the server's answer, so an endpoint that accepts the connection and
// then stays silent would hang a command forever. The limit applies per request
// attempt, from the moment the request has been sent until the response
// headers arrive; it never cuts an upload or download that is already streaming.
const defaultResponseTimeout = 60 * time.Second

// A server-side copy or a batch delete does its work before the answer: some
// S3-compatible servers send no headers until a multi-gigabyte CopyObject or a
// 1000-key DeleteObjects has finished. Those requests wait at least this long,
// so the default limit cannot abort them halfway and have the SDK repeat the
// whole operation.
const serverSideResponseTimeout = 30 * time.Minute

// serverSideTimeout is the limit for server-side operations given the general
// one: never shorter than serverSideResponseTimeout, and unlimited when the
// general limit is.
func serverSideTimeout(general time.Duration) time.Duration {
	if general == 0 {
		return 0
	}
	return max(general, serverSideResponseTimeout)
}

// serverSide returns the per-operation options for CopyObject and
// DeleteObjects; none when the default client already fits.
func (c *Client) serverSide() []func(*s3.Options) {
	if c.serverSideHTTP == nil {
		return nil
	}
	return []func(*s3.Options){func(o *s3.Options) { o.HTTPClient = c.serverSideHTTP }}
}

// responseTimeout reads SCC_TIMEOUT: a Go duration ("30s", "2m") or a bare
// number of seconds; "0" waits forever. The default is 60 seconds.
func responseTimeout() (time.Duration, error) {
	raw := os.Getenv("SCC_TIMEOUT")
	if raw == "" {
		return defaultResponseTimeout, nil
	}
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
		raw = fmt.Sprintf("%gs", seconds)
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("SCC_TIMEOUT %q is not a duration such as 30s, 2m or 0 (unlimited)", os.Getenv("SCC_TIMEOUT"))
	}
	return d, nil
}

func httpClient(responseHeaderTimeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	return &http.Client{Transport: transport}
}

// Ref is a fully qualified object location.
type Ref struct {
	Account string
	Bucket  string
	Key     string
}
