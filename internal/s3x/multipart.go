package s3x

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Multipart limits. They are variables so tests can work with tiny parts.
var (
	// multipartThreshold is the largest local file sent in one PutObject.
	multipartThreshold int64 = 64 << 20
	// partSize is the smallest part. It grows for objects that would
	// otherwise need more than maxParts parts.
	partSize int64 = 16 << 20
	// partConcurrency is how many parts of one object are sent at once. A
	// stream keeps that many parts in memory.
	partConcurrency = 4
	// maxCopySize is the largest object CopyObject takes (5 GiB on AWS);
	// larger ones are copied in ranges with UploadPartCopy.
	maxCopySize  int64 = 5 << 30
	copyPartSize int64 = 512 << 20
)

const (
	maxParts      = 10000
	maxObjectSize = 5 << 40
	abortTimeout  = 30 * time.Second
)

// partSizeFor returns the part size for an object of size bytes (-1 when the
// size is unknown): at least min, and large enough that the object fits in
// maxParts parts, rounded up to a whole MiB.
func partSizeFor(size, min int64) int64 {
	if size <= min*maxParts {
		return min
	}
	ps := (size + maxParts - 1) / maxParts
	const mib = 1 << 20
	return (ps + mib - 1) / mib * mib
}

// Put uploads body as key; size is -1 when it is not known. A body that is an
// io.ReaderAt of known size, such as a local file, is read in place, and one
// larger than multipartThreshold goes up in parts sent side by side. Any other
// reader, such as a request body, is read one part at a time into memory, so
// the upload starts before the body has fully arrived. progress, when not
// nil, receives the number of bytes sent, and a negative number when the SDK
// rewinds a part to send it again.
func (c *Client) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string, progress func(int64)) error {
	if size > maxObjectSize {
		return fmt.Errorf("%q is %d bytes; S3 objects are at most 5 TiB", key, size)
	}
	if ra, ok := body.(io.ReaderAt); ok && size >= 0 {
		if size <= multipartThreshold {
			return c.putOnce(ctx, bucket, key, io.NewSectionReader(ra, 0, size), size, contentType, progress)
		}
		ps := partSizeFor(size, partSize)
		count := int32((size + ps - 1) / ps)
		return c.putParts(ctx, bucket, key, contentType, func(n int32) (io.ReadSeeker, int64, error) {
			if n > count {
				return nil, 0, nil
			}
			offset := int64(n-1) * ps
			length := min(ps, size-offset)
			return io.NewSectionReader(ra, offset, length), length, nil
		}, progress)
	}

	ps := partSizeFor(size, partSize)
	first := make([]byte, ps)
	n, err := io.ReadFull(body, first)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return c.putOnce(ctx, bucket, key, bytes.NewReader(first[:n]), int64(n), contentType, progress)
	}
	if err != nil {
		return err
	}
	pending, done := first, false
	return c.putParts(ctx, bucket, key, contentType, func(n int32) (io.ReadSeeker, int64, error) {
		buf := pending
		pending = nil
		if buf == nil {
			if done {
				return nil, 0, nil
			}
			buf = make([]byte, ps)
			m, err := io.ReadFull(body, buf)
			switch {
			case err == io.EOF:
				return nil, 0, nil
			case err == io.ErrUnexpectedEOF:
				buf, done = buf[:m], true
			case err != nil:
				return nil, 0, err
			}
		}
		if n > maxParts {
			return nil, 0, fmt.Errorf("the upload is larger than %d parts of %d bytes", maxParts, ps)
		}
		return bytes.NewReader(buf), int64(len(buf)), nil
	}, progress)
}

func (c *Client) putOnce(ctx context.Context, bucket, key string, body io.ReadSeeker, size int64, contentType string, progress func(int64)) error {
	in := &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          counted(body, progress),
		ContentLength: aws.Int64(size),
	}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	_, err := c.PutObject(ctx, in)
	return err
}

// putParts sends a multipart upload. next returns part n's body and length,
// or a nil body once there are no more parts.
func (c *Client) putParts(ctx context.Context, bucket, key, contentType string, next func(n int32) (io.ReadSeeker, int64, error), progress func(int64)) error {
	in := &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	u, err := c.startUpload(ctx, in)
	if err != nil {
		return err
	}
	parts, err := runParts(ctx, func(n int32) (partFunc, error) {
		body, length, err := next(n)
		if err != nil || body == nil {
			return nil, err
		}
		return func(ctx context.Context) (types.CompletedPart, error) {
			out, err := c.UploadPart(ctx, &s3.UploadPartInput{
				Bucket:        aws.String(bucket),
				Key:           aws.String(key),
				UploadId:      aws.String(u.id),
				PartNumber:    aws.Int32(n),
				Body:          counted(body, progress),
				ContentLength: aws.Int64(length),
			})
			if err != nil {
				return types.CompletedPart{}, err
			}
			return types.CompletedPart{PartNumber: aws.Int32(n), ETag: out.ETag}, nil
		}, nil
	})
	return u.finish(ctx, parts, err)
}

// Copy copies src to key in bucket on the server; size is the source's size.
// Objects larger than maxCopySize are copied in ranges, since CopyObject
// refuses them.
func (c *Client) Copy(ctx context.Context, bucket, key string, src Ref, size int64) error {
	if size <= maxCopySize {
		_, err := c.CopyObject(ctx, &s3.CopyObjectInput{
			Bucket:     aws.String(bucket),
			Key:        aws.String(key),
			CopySource: aws.String(escapeCopySource(src.Bucket, src.Key)),
		})
		return err
	}
	return c.copyParts(ctx, bucket, key, src)
}

// copyParts copies a large object with UploadPartCopy. CopyObject carries the
// source's headers and metadata over by itself; a multipart upload starts
// empty, so they are read with HEAD and passed on. Object tags are not copied.
// Every range must come from the same version of the source, which the
// ETag condition makes sure of.
func (c *Client) copyParts(ctx context.Context, bucket, key string, src Ref) error {
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(src.Bucket), Key: aws.String(src.Key)})
	if err != nil {
		return err
	}
	size := aws.ToInt64(head.ContentLength)
	u, err := c.startUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:             aws.String(bucket),
		Key:                aws.String(key),
		ContentType:        head.ContentType,
		CacheControl:       head.CacheControl,
		ContentEncoding:    head.ContentEncoding,
		ContentDisposition: head.ContentDisposition,
		ContentLanguage:    head.ContentLanguage,
		Metadata:           head.Metadata,
	})
	if err != nil {
		return err
	}
	ps := partSizeFor(size, copyPartSize)
	count := int32((size + ps - 1) / ps)
	source := escapeCopySource(src.Bucket, src.Key)
	parts, err := runParts(ctx, func(n int32) (partFunc, error) {
		if n > count {
			return nil, nil
		}
		first := int64(n-1) * ps
		last := min(first+ps, size) - 1
		return func(ctx context.Context) (types.CompletedPart, error) {
			out, err := c.UploadPartCopy(ctx, &s3.UploadPartCopyInput{
				Bucket:            aws.String(bucket),
				Key:               aws.String(key),
				UploadId:          aws.String(u.id),
				PartNumber:        aws.Int32(n),
				CopySource:        aws.String(source),
				CopySourceRange:   aws.String(fmt.Sprintf("bytes=%d-%d", first, last)),
				CopySourceIfMatch: head.ETag,
			})
			if err != nil {
				return types.CompletedPart{}, err
			}
			part := types.CompletedPart{PartNumber: aws.Int32(n)}
			if out.CopyPartResult != nil {
				part.ETag = out.CopyPartResult.ETag
			}
			return part, nil
		}, nil
	})
	return u.finish(ctx, parts, err)
}

type upload struct {
	c           *Client
	bucket, key string
	id          string
}

func (c *Client) startUpload(ctx context.Context, in *s3.CreateMultipartUploadInput) (*upload, error) {
	out, err := c.CreateMultipartUpload(ctx, in)
	if err != nil {
		return nil, err
	}
	return &upload{c: c, bucket: aws.ToString(in.Bucket), key: aws.ToString(in.Key), id: aws.ToString(out.UploadId)}, nil
}

// finish completes the upload, or aborts it when err (from sending the parts)
// or the completion failed.
func (u *upload) finish(ctx context.Context, parts []types.CompletedPart, err error) error {
	if err == nil {
		sort.Slice(parts, func(i, j int) bool { return aws.ToInt32(parts[i].PartNumber) < aws.ToInt32(parts[j].PartNumber) })
		_, err = u.c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
			Bucket:          aws.String(u.bucket),
			Key:             aws.String(u.key),
			UploadId:        aws.String(u.id),
			MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
		})
		if err == nil {
			return nil
		}
	}
	return u.abort(ctx, err)
}

// abort removes the parts already sent, which would otherwise keep using
// storage. It runs after Ctrl-C too, so it does not use the cancelled context.
func (u *upload) abort(ctx context.Context, cause error) error {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
	defer cancel()
	_, err := u.c.AbortMultipartUpload(actx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(u.bucket),
		Key:      aws.String(u.key),
		UploadId: aws.String(u.id),
	})
	if err != nil {
		return fmt.Errorf("%w (the incomplete upload %s of %q could not be removed and keeps using storage until it is aborted: %v)", cause, u.id, u.key, err)
	}
	return cause
}

// partFunc sends one part.
type partFunc func(ctx context.Context) (types.CompletedPart, error)

// runParts asks next for parts 1, 2, ... until it returns nil, and sends up to
// partConcurrency of them at once. A slot is taken before next runs, so a
// stream holds at most partConcurrency parts in memory. The first failure
// cancels the parts in flight and is returned once they have stopped.
func runParts(ctx context.Context, next func(n int32) (partFunc, error)) ([]types.CompletedPart, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		parts []types.CompletedPart
		first error
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if first == nil {
			first = err
			cancel()
		}
	}
	slots := make(chan struct{}, partConcurrency)
	for n := int32(1); ; n++ {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		send, err := next(n)
		if err != nil || send == nil {
			<-slots
			if err != nil {
				fail(err)
			}
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			part, err := send(ctx)
			if err != nil {
				fail(err)
				return
			}
			mu.Lock()
			parts = append(parts, part)
			mu.Unlock()
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return parts, nil
}

// counted reports the bytes read from body to progress. Over plain http the
// SDK reads a body once to sign it, then rewinds it and reads it again to send
// it, and a retry rewinds it as well; a seek takes back what was reported
// past the new position, so each byte counts once.
func counted(body io.ReadSeeker, progress func(int64)) io.ReadSeeker {
	if progress == nil {
		return body
	}
	return &countingReader{r: body, progress: progress}
}

type countingReader struct {
	r        io.ReadSeeker
	progress func(int64)
	pos      int64 // the bytes reported so far
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.pos += int64(n)
		c.progress(int64(n))
	}
	return n, err
}

func (c *countingReader) Seek(offset int64, whence int) (int64, error) {
	pos, err := c.r.Seek(offset, whence)
	if err == nil && pos != c.pos {
		c.progress(pos - c.pos)
		c.pos = pos
	}
	return pos, err
}
