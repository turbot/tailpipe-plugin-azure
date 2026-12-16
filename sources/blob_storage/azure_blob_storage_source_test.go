package blob_storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"

	"github.com/turbot/tailpipe-plugin-sdk/types"
)

const testBlobBody = `{"records":[{"operationName":"MICROSOFT.RESOURCES/DEPLOYMENTS/WRITE"}]}`

// fakeContainer serves every blob read with the same body and records each requested path,
// so a test can tell whether DownloadArtifact read the blob at all.
type fakeContainer struct {
	mu    sync.Mutex
	reads []string
}

func (f *fakeContainer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reads = append(f.reads, r.URL.EscapedPath())
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-ms-blob-type", "BlockBlob")
	_, _ = w.Write([]byte(testBlobBody))
}

func (f *fakeContainer) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reads)
}

// newTestSource returns a source whose client talks to a local fake container and whose temp dir
// sits two levels below root, so a name with dot-dot segments can reach a sibling of it.
func newTestSource(t *testing.T) (*AzureBlobStorageSource, *fakeContainer, string) {
	t.Helper()

	fake := &fakeContainer{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	client, err := container.NewClientWithNoCredential(srv.URL+"/insights-logs", &container.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Transport: srv.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("creating container client: %v", err)
	}

	root := t.TempDir()
	tempDir := filepath.Join(root, "collection", "artifacts")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatalf("creating temp dir: %v", err)
	}

	s := &AzureBlobStorageSource{client: client}
	s.TempDir = tempDir
	return s, fake, root
}

// filesOutside lists every file and directory under root that is not the temp dir, one of its parents, or inside it.
func filesOutside(t *testing.T, root, tempDir string) []string {
	t.Helper()
	var outside []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root || strings.HasPrefix(tempDir, p+string(filepath.Separator)) {
			return nil
		}
		rel, err := filepath.Rel(tempDir, p)
		if err != nil {
			return err
		}
		if rel != "." && !filepath.IsLocal(rel) {
			outside = append(outside, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return outside
}

// A blob whose name climbs out of the temp dir with dot-dot segments, as anyone who can write to
// the container can upload, is refused with an error naming it: nothing is read or written outside.
func TestDownloadArtifact_RefusesBlobNameOutsideTempDir(t *testing.T) {
	names := []string{
		"../../planted/config.json",
		"../outside.json",
		"insights-logs/../../../planted/deep.json",
		"..",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			s, fake, root := newTestSource(t)

			err := s.DownloadArtifact(context.Background(), &types.ArtifactInfo{Name: name})
			if err == nil {
				t.Fatalf("DownloadArtifact(%q) returned no error", name)
			}
			if !strings.Contains(err.Error(), "not inside the collection temp dir") || !strings.Contains(err.Error(), name) {
				t.Errorf("DownloadArtifact(%q) error = %v, want the refusal naming the blob", name, err)
			}
			if got := filesOutside(t, root, s.TempDir); len(got) > 0 {
				t.Errorf("DownloadArtifact(%q) wrote outside the temp dir: %v", name, got)
			}
			if n := fake.readCount(); n != 0 {
				t.Errorf("DownloadArtifact(%q) read the blob %d time(s), want none", name, n)
			}
		})
	}
}

// An ordinary blob name is still downloaded, into the temp dir under its own name, as before.
func TestDownloadArtifact_WritesBlobInsideTempDir(t *testing.T) {
	names := map[string]string{
		"resourceId=/SUBSCRIPTIONS/0000/y=2025/m=06/d=06/h=00/m=00/PT1H.json": "resourceId=/SUBSCRIPTIONS/0000/y=2025/m=06/d=06/h=00/m=00/PT1H.json",
		// an inner dot-dot that stays inside is still a local path
		"logs/archive/../2025-06-06.json": "logs/2025-06-06.json",
	}
	for name, want := range names {
		t.Run(name, func(t *testing.T) {
			s, fake, root := newTestSource(t)

			// OnArtifactDownloaded fails for want of a running collection; the download itself is what is tested
			err := s.DownloadArtifact(context.Background(), &types.ArtifactInfo{Name: name})
			if err != nil && strings.Contains(err.Error(), "not inside the collection temp dir") {
				t.Fatalf("DownloadArtifact(%q) refused a local name: %v", name, err)
			}

			got, readErr := os.ReadFile(filepath.Join(s.TempDir, filepath.FromSlash(want)))
			if readErr != nil {
				t.Fatalf("DownloadArtifact(%q) did not write %s: %v (download error: %v)", name, want, readErr, err)
			}
			if string(got) != testBlobBody {
				t.Errorf("DownloadArtifact(%q) wrote %q, want %q", name, got, testBlobBody)
			}
			if n := fake.readCount(); n != 1 {
				t.Errorf("DownloadArtifact(%q) read the blob %d time(s), want 1", name, n)
			}
			if outside := filesOutside(t, root, s.TempDir); len(outside) > 0 {
				t.Errorf("DownloadArtifact(%q) wrote outside the temp dir: %v", name, outside)
			}
		})
	}
}
