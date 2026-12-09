package s3x

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// Object is one listed key. The JSON names are part of the Web API, so they
// stay snake_case like every other response rather than following Go's default.
type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
	ETag         string    `json:"etag"`
}

// Listing holds one directory level unless Recursive was requested.
type Listing struct {
	Prefixes     []string
	Objects      []Object
	Truncated    bool    // more keys exist than were returned
	Cursor       string  // continuation token for the next page, empty on the last one
	HasMatches   bool    `json:"-"` // includes the hidden folder placeholder
	FolderMarker *Object `json:"-"`
}

func (c *Client) Buckets(ctx context.Context) ([]string, error) {
	out, err := c.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(out.Buckets))
	for _, b := range out.Buckets {
		names = append(names, aws.ToString(b.Name))
	}
	return names, nil
}

// List returns one level (or everything when recursive). maxKeys > 0 stops after
// that many entries (objects plus directories) and marks the result Truncated
// when more exist. S3 returns at most 1000 keys per request whatever MaxKeys
// asks for, so a larger limit takes several pages.
func (c *Client) List(ctx context.Context, bucket, prefix string, recursive bool, maxKeys int32) (*Listing, error) {
	res := &Listing{}
	cursor := ""
	for {
		var pageMax int32
		if maxKeys > 0 {
			pageMax = maxKeys - res.entries()
		}
		page, err := c.listObjects(ctx, bucket, prefix, recursive, pageMax, cursor)
		if err != nil {
			return nil, err
		}
		res.add(page, prefix)
		next := aws.ToString(page.NextContinuationToken)
		// A token that does not move would ask for the same page forever.
		if !aws.ToBool(page.IsTruncated) || next == "" || next == cursor {
			break
		}
		cursor = next
		if maxKeys > 0 && res.entries() >= maxKeys {
			res.Truncated, res.Cursor = true, cursor
			break
		}
	}
	sort.Strings(res.Prefixes)
	return res, nil
}

func (l *Listing) entries() int32 { return int32(len(l.Objects) + len(l.Prefixes)) }

func (c *Client) listObjects(ctx context.Context, bucket, prefix string, recursive bool, maxKeys int32, cursor string) (*s3.ListObjectsV2Output, error) {
	in := &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix)}
	if !recursive {
		in.Delimiter = aws.String("/")
	}
	if maxKeys > 0 {
		in.MaxKeys = aws.Int32(maxKeys)
	}
	if cursor != "" {
		in.ContinuationToken = aws.String(cursor)
	}
	return c.ListObjectsV2(ctx, in)
}

// ListPage returns a single page plus the token needed to fetch the next one.
// An empty cursor starts at the beginning; an empty result cursor means the end.
func (c *Client) ListPage(ctx context.Context, bucket, prefix string, recursive bool, maxKeys int32, cursor string) (*Listing, error) {
	page, err := c.listObjects(ctx, bucket, prefix, recursive, maxKeys, cursor)
	if err != nil {
		return nil, err
	}
	res := &Listing{}
	res.add(page, prefix)
	res.Truncated = aws.ToBool(page.IsTruncated)
	if res.Truncated {
		res.Cursor = aws.ToString(page.NextContinuationToken)
	}
	return res, nil
}

func (l *Listing) add(page *s3.ListObjectsV2Output, prefix string) {
	l.HasMatches = l.HasMatches || len(page.Contents) > 0 || len(page.CommonPrefixes) > 0
	for _, o := range page.Contents {
		key := aws.ToString(o.Key)
		object := Object{
			Key: key, Size: aws.ToInt64(o.Size), LastModified: aws.ToTime(o.LastModified), ETag: aws.ToString(o.ETag),
		}
		// Skip the zero-byte "dir/" placeholder for the folder being listed, but
		// never a real object that merely happens to equal the prefix.
		if key == prefix && strings.HasSuffix(prefix, "/") {
			l.FolderMarker = &object
			continue
		}
		l.Objects = append(l.Objects, object)
	}
	for _, cp := range page.CommonPrefixes {
		l.Prefixes = append(l.Prefixes, aws.ToString(cp.Prefix))
	}
}

func (c *Client) Get(ctx context.Context, bucket, key string) (*s3.GetObjectOutput, error) {
	return c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
}

func (c *Client) GetRange(ctx context.Context, bucket, key, rng string) (*s3.GetObjectOutput, error) {
	in := &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if rng != "" {
		in.Range = aws.String(rng)
	}
	return c.GetObject(ctx, in)
}

// ListedObject probes a key without requiring permission to read its contents.
// S3 lists keys in order, so an exact key is the first prefix match. The zero
// Object (an empty Key) means the key does not exist.
func (c *Client) ListedObject(ctx context.Context, bucket, key string) (Object, error) {
	probe, err := c.ListPage(ctx, bucket, key, false, 1, "")
	if err != nil {
		return Object{}, err
	}
	if len(probe.Objects) > 0 && probe.Objects[0].Key == key {
		return probe.Objects[0], nil
	}
	return Object{}, nil
}

// Lookup reads an object's metadata with HEAD, which shares the permission GET
// needs. A policy can allow listing while denying HEAD, and S3 answers a HEAD
// for a missing key with 403 instead of 404 when the caller may not list the
// bucket; both cases are settled by listing instead. A missing key is either a
// not-found error or the zero Object.
func (c *Client) Lookup(ctx context.Context, bucket, key string) (Object, error) {
	object, err := c.Stat(ctx, bucket, key)
	if IsForbidden(err) {
		return c.ListedObject(ctx, bucket, key)
	}
	return object, err
}

// IsForbidden reports whether the service answered with HTTP 403.
func IsForbidden(err error) bool {
	var responseErr interface{ HTTPStatusCode() int }
	return errors.As(err, &responseErr) && responseErr.HTTPStatusCode() == http.StatusForbidden
}

// Exists reports whether key is an object in bucket.
func (c *Client) Exists(ctx context.Context, bucket, key string) (bool, error) {
	object, err := c.Lookup(ctx, bucket, key)
	if IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return object.Key == key, nil
}

// IsDir reports whether key names a directory: some object lives under key/.
func (c *Client) IsDir(ctx context.Context, bucket, key string) (bool, error) {
	prefix := key
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	probe, err := c.ListPage(ctx, bucket, prefix, true, 1, "")
	if err != nil {
		return false, err
	}
	return probe.HasMatches, nil
}

// Stat reads an object's metadata without its body. The web UI uses it to warn
// about an overwrite before uploading, where the local listing only covers the
// pages that have been loaded so far.
func (c *Client) Stat(ctx context.Context, bucket, key string) (Object, error) {
	out, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return Object{}, err
	}
	return Object{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		LastModified: aws.ToTime(out.LastModified),
		ETag:         aws.ToString(out.ETag),
	}, nil
}

func (c *Client) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	// shortcut: the SDK must rewind the body to hash it, so non-seekable input
	// (an HTTP request body) is spilled to a temp file. Upgrade to presigned
	// streaming or multipart upload if very large web uploads matter.
	if _, ok := body.(io.ReadSeeker); !ok {
		f, err := os.CreateTemp("", "scc-upload-*")
		if err != nil {
			return err
		}
		defer func() { f.Close(); os.Remove(f.Name()) }()
		n, err := io.Copy(f, body)
		if err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		body, size = f, n
	}
	in := &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Body:   body,
	}
	if size >= 0 {
		in.ContentLength = aws.Int64(size)
	}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	_, err := c.PutObject(ctx, in)
	return err
}

func (c *Client) Delete(ctx context.Context, bucket, key string) error {
	_, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	return err
}

// DeleteFailure names an object the service refused to delete.
type DeleteFailure struct {
	Key  string
	Code string
}

// DeleteResult accounts for every key given to DeleteKeys, so the caller can
// keep a complete audit log while printing only a short summary.
type DeleteResult struct {
	Deleted []string        // removed by the service
	Failed  []DeleteFailure // refused by the service, one entry per object
	// Unconfirmed keys were in a request that ended without an answer
	// (interrupted, timed out, connection lost): the service may already have
	// removed some or all of them.
	Unconfirmed []string
	// NotAttempted keys were never sent because an earlier batch failed.
	NotAttempted []string
}

// DeleteError reports objects a multi-object delete refused. The request
// itself succeeds (HTTP 200) and the refusals come in its body, so there is no
// SDK error to carry the service's code; this one does, as a smithy.APIError,
// which is what Hint goes by.
type DeleteError struct {
	Key    string // the first object refused
	Code   string // its error code, e.g. AccessDenied
	Failed int    // how many objects in the batch were refused
}

func (e *DeleteError) Error() string {
	return fmt.Sprintf("could not delete %q: %s (%d failed object(s))", e.Key, e.Code, e.Failed)
}
func (e *DeleteError) ErrorCode() string             { return e.Code }
func (e *DeleteError) ErrorMessage() string          { return e.Error() }
func (e *DeleteError) ErrorFault() smithy.ErrorFault { return smithy.FaultUnknown }

// DeleteKeys deletes exactly the selected keys, 1000 per request, and stops at
// the first batch that fails.
func (c *Client) DeleteKeys(ctx context.Context, bucket string, keys []string) (DeleteResult, error) {
	res := DeleteResult{Deleted: make([]string, 0, len(keys))}
	for start := 0; start < len(keys); start += 1000 {
		end := min(start+1000, len(keys))
		batch := keys[start:end]
		objects := make([]types.ObjectIdentifier, 0, len(batch))
		for _, key := range batch {
			objects = append(objects, types.ObjectIdentifier{Key: aws.String(key)})
		}
		out, err := c.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket), Delete: &types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		})
		if err != nil {
			res.Unconfirmed, res.NotAttempted = batch, keys[end:]
			return res, err
		}
		failed := make(map[string]bool, len(out.Errors))
		for _, e := range out.Errors {
			key, code := aws.ToString(e.Key), aws.ToString(e.Code)
			failed[key] = true
			res.Failed = append(res.Failed, DeleteFailure{Key: key, Code: code})
		}
		for _, key := range batch {
			if !failed[key] {
				res.Deleted = append(res.Deleted, key)
			}
		}
		if len(out.Errors) > 0 {
			res.NotAttempted = keys[end:]
			first := out.Errors[0]
			return res, &DeleteError{Key: aws.ToString(first.Key), Code: aws.ToString(first.Code), Failed: len(out.Errors)}
		}
	}
	return res, nil
}

// DeletePrefix removes every object under prefix, batching as the API requires.
func (c *Client) DeletePrefix(ctx context.Context, bucket, prefix string) (int, error) {
	if prefix == "" {
		return 0, errors.New("refusing to delete a whole bucket at once; name a prefix, e.g. scc rm -r acct://bucket/dir/")
	}
	listed, err := c.List(ctx, bucket, prefix, true, 0)
	if err != nil {
		return 0, err
	}
	keys := make([]string, 0, len(listed.Objects)+1)
	for _, o := range listed.Objects {
		keys = append(keys, o.Key)
	}
	// List hides the "dir/" placeholder object; it goes as well.
	if listed.FolderMarker != nil {
		keys = append(keys, listed.FolderMarker.Key)
	}
	// DeleteKeys reports the objects the service refused, which a quiet
	// DeleteObjects only lists in its response body under a 200 status.
	res, err := c.DeleteKeys(ctx, bucket, keys)
	return len(res.Deleted), err
}

func (c *Client) Copy(ctx context.Context, bucket, key string, src Ref) error {
	_, err := c.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(bucket),
		Key:        aws.String(key),
		CopySource: aws.String(escapeCopySource(src.Bucket, src.Key)),
	})
	return err
}

// MkBucket creates a bucket. AWS outside us-east-1 requires the region as the
// location constraint, while other S3 services ignore the field or reject a
// value they do not know (R2's "auto" region, a Ceph zonegroup with another
// name). So the constraint is only sent once the service has asked for it.
func (c *Client) MkBucket(ctx context.Context, bucket string) error {
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "IllegalLocationConstraintException" {
		_, err = c.CreateBucket(ctx, &s3.CreateBucketInput{
			Bucket: aws.String(bucket),
			CreateBucketConfiguration: &types.CreateBucketConfiguration{
				LocationConstraint: types.BucketLocationConstraint(c.Options().Region),
			},
		})
	}
	return err
}

func (c *Client) RemoveBucket(ctx context.Context, bucket string) error {
	_, err := c.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	return err
}

// escapeCopySource percent-encodes everything in the key except unreserved
// characters and '/'. url.PathEscape leaves '+', '&', '=' and others as they
// are, and a service that decodes the header like a query string turns a raw
// '+' into a space, so "a+b.txt" would be copied from "a b.txt".
func escapeCopySource(bucket, key string) string {
	var b strings.Builder
	b.WriteString(bucket)
	b.WriteByte('/')
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '/' || c == '-' || c == '_' || c == '.' || c == '~' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
