package backup

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The delete path as production runs it: the S3 store against a server answering with an R2-shaped XML error, wrapped
// the way Prune wraps it.
func TestS3DeleteLockRefusal(t *testing.T) {
	const locked = "The object is locked by the bucket policy."
	for _, tc := range []struct {
		status        int
		code, message string
		want          bool
	}{
		{http.StatusConflict, "ObjectLockedByBucketPolicy", locked, true},
		{http.StatusForbidden, "AccessDenied", locked, true},
		{http.StatusForbidden, "", locked, true},
		{http.StatusForbidden, "SomeUnknownCode", locked, true},
		{http.StatusForbidden, "AccessDenied", "Access Denied.", false},
		{http.StatusForbidden, "", "", false}, // no error document: minio-go reads it as AccessDenied
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tc.message == "" {
				w.WriteHeader(tc.status)
				return
			}
			s3Err(w, tc.status, tc.code, tc.message)
		}))
		st, err := NewS3(S3Options{Endpoint: strings.TrimPrefix(srv.URL, "http://"), Bucket: "bkt", Region: "us-east-1",
			AccessKey: "k", SecretKey: "s", Insecure: true, Lookup: "path"})
		if err != nil {
			t.Fatal(err)
		}
		key := objectKey("bkp_01jbzzzzzzzzzzzzzzzzzzzzzz", manifestName)
		err = st.Delete(context.Background(), key)
		srv.Close()
		if err == nil {
			t.Fatalf("%d %q: delete succeeded", tc.status, tc.code)
		}
		if got := isLockRefusal(fmt.Errorf("delete %s: %w", key, err)); got != tc.want {
			t.Errorf("%d %q %q: isLockRefusal = %v, want %v", tc.status, tc.code, tc.message, got, tc.want)
		}
		if resp, ok := errorResponse(err); !ok || (tc.code != "" && resp.Code != tc.code) {
			t.Errorf("%d %q: error code = %q (found %v)", tc.status, tc.code, resp.Code, ok)
		}
	}
}
