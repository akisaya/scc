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
	return &Client{Client: s3.New(opts), Acct: a}, nil
}

// The SDK's HTTP client bounds connecting and the TLS handshake but not the
// wait for the server's answer, so an endpoint that accepts the connection and
// then stays silent would hang a command forever. The limit applies per request
// attempt, from the moment the request has been sent until the response
// headers arrive; it never cuts a transfer that is already streaming.
const defaultResponseTimeout = 60 * time.Second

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
	// Transfers run several files, each in several parts, side by side. The
	// default keeps only 2 idle connections per host, so the rest would be
	// closed after every request and opened again for the next.
	transport.MaxIdleConnsPerHost = 64
	return &http.Client{Transport: transport}
}

// Ref is a fully qualified object location.
type Ref struct {
	Account string
	Bucket  string
	Key     string
}
