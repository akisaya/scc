package s3x

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// IsNotFound reports whether err means "this key or bucket does not exist".
// Gateways disagree on which error type they return, so the shape of the
// message is checked as well; a 404 can never mean a successful operation.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	var notFound *types.NotFound
	var noSuchKey *types.NoSuchKey
	if errors.As(err, &notFound) || errors.As(err, &noSuchKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "StatusCode: 404") ||
		strings.Contains(msg, "NoSuchKey") ||
		strings.Contains(msg, "NotFound")
}

// codeHints maps the error code a service answers with to one actionable
// sentence.
var codeHints = map[string]string{
	"SignatureDoesNotMatch":              "the access key exists but the secret key is wrong or truncated; re-check secret_key",
	"InvalidAccessKeyId":                 "this access key does not exist on the endpoint; check -access-key and the endpoint URL",
	"RequestTimeTooSkewed":               "the local clock differs from the server; sync the system time",
	"AccessDenied":                       "the credentials are valid but not allowed to do this; check the account's permissions",
	"Forbidden":                          "the credentials are valid but not allowed to do this; check the account's permissions",
	"BucketNotEmpty":                     "the bucket is not empty; delete the objects you mean to, e.g. scc rm -r acct://bucket/<prefix>",
	"NoSuchBucket":                       "no such bucket on this account; run: scc lb <account>",
	"NoSuchKey":                          "no object has this key; list its directory with scc ls to see what is there",
	"InvalidBucketName":                  "bucket names are 3-63 characters of lowercase letters, digits, '.' and '-', and start and end with a letter or digit",
	"BucketAlreadyExists":                "bucket names are shared by every account on the service and this one is taken; pick another name",
	"BucketAlreadyOwnedByYou":            "this account already has a bucket with this name",
	"EntityTooLarge":                     "the object is larger than the service accepts in one upload (5 GiB on AWS); scc does not do multipart uploads",
	"IllegalLocationConstraintException": "the bucket is in another region than the account's; check -region",
}

// Hint turns a failure that the service or the network reported into one
// actionable sentence. It goes by the error's type and the service's error
// code, never by the whole message: the message also holds what the user
// typed, and a missing "timeout.log" is not a network problem.
func Hint(err error) string {
	if err == nil {
		return ""
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		if apiErr.ErrorCode() == "InvalidRequest" && strings.Contains(apiErr.ErrorMessage(), "copy source is larger") {
			return "the service copies at most 5 GiB in one request (AWS); scc does not do multipart copies, so download and upload it elsewhere"
		}
		return codeHints[apiErr.ErrorCode()]
	}
	var verifyErr *tls.CertificateVerificationError
	var authorityErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	if errors.As(err, &verifyErr) || errors.As(err, &authorityErr) || errors.As(err, &hostnameErr) || errors.As(err, &invalidErr) {
		return "the endpoint's TLS certificate is not trusted; fix the certificate or the CA bundle"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "the endpoint did not answer in time; check the endpoint and your network, or raise SCC_TIMEOUT"
	}
	var dnsErr *net.DNSError
	var opErr *net.OpError
	if errors.As(err, &dnsErr) || errors.As(err, &opErr) {
		return "cannot reach the endpoint; check -endpoint and your network"
	}
	return ""
}

// Describe shortens the SDK's error text. "operation error S3: GetObject,
// https response error StatusCode: 404, RequestID: ..., HostID: ..., api error
// NoSuchKey: The specified key does not exist." becomes "GetObject: NoSuchKey:
// The specified key does not exist. (HTTP 404, request ID ...)". Text that
// wraps the SDK error ("deleted 3 object(s) before error: ...") is kept.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	var opErr *smithy.OperationError
	var apiErr smithy.APIError
	if !errors.As(err, &opErr) || !errors.As(err, &apiErr) {
		return msg
	}
	short := fmt.Sprintf("%s: %s", opErr.Operation(), apiErr.ErrorCode())
	if m := apiErr.ErrorMessage(); m != "" && m != apiErr.ErrorCode() {
		short += ": " + m
	}
	var details []string
	var respErr *smithyhttp.ResponseError
	if errors.As(err, &respErr) {
		details = append(details, fmt.Sprintf("HTTP %d", respErr.HTTPStatusCode()))
	}
	var withID interface{ ServiceRequestID() string }
	if errors.As(err, &withID) && withID.ServiceRequestID() != "" {
		details = append(details, "request ID "+withID.ServiceRequestID())
	}
	if len(details) > 0 {
		short += " (" + strings.Join(details, ", ") + ")"
	}
	return strings.Replace(msg, opErr.Error(), short, 1)
}
