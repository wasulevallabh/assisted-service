package agentbasedinstaller

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-openapi/strfmt"
	manifestsclient "github.com/openshift/assisted-service/client/manifests"
	"github.com/openshift/assisted-service/models"
	logrustest "github.com/sirupsen/logrus/hooks/test"
)

const (
	patchTestBaseName    = "image-digest-mirror-set.yaml"
	patchTestPatchName   = "image-digest-mirror-set.yaml.patch"
	patchTestBaseContent = `apiVersion: config.openshift.io/v1
kind: ImageDigestMirrorSet
metadata:
  name: image-digest-mirror-set
spec:
  imageDigestMirrors:
    - source: registry.example.com/team
      mirrors:
        - mirror.example.com/team
`
	patchTestPatchContent = `- op: add
  path: /spec/imageDigestMirrors/0/mirrorSourcePolicy
  value: NeverContactSource
`
)

func newPatchTestManifestClient() (*mockManifestTransport, *manifestsclient.Client) {
	transport := NewMockManifestTransport()
	return transport, manifestsclient.New(transport, nil, nil)
}

func newPatchTestCluster() *models.Cluster {
	clusterID := strfmt.UUID("e679ea3f-3b85-40e0-8dc9-82fd6945d9b2")
	return &models.Cluster{ID: &clusterID}
}

func registerPatchTestManifests(t *testing.T, fsys fstest.MapFS, transport *mockManifestTransport, client *manifestsclient.Client) error {
	t.Helper()
	logger, _ := logrustest.NewNullLogger()
	return RegisterExtraManifests(fsys, context.Background(), logger, client, newPatchTestCluster())
}

// TestRegisterExtraManifestsRegistersPatches verifies that supported patch
// inputs are registered with their original filename and content rather than
// being silently skipped by the filename selector.
func TestRegisterExtraManifestsRegistersPatches(t *testing.T) {
	tests := []struct {
		name string
		fsys fstest.MapFS
		want map[string]string
	}{
		{
			name: "base yaml and patch are both registered",
			fsys: fstest.MapFS{
				patchTestBaseName:  {Data: []byte(patchTestBaseContent)},
				patchTestPatchName: {Data: []byte(patchTestPatchContent)},
			},
			want: map[string]string{
				patchTestBaseName:  patchTestBaseContent,
				patchTestPatchName: patchTestPatchContent,
			},
		},
		{
			name: "patch-only input is registered",
			fsys: fstest.MapFS{
				patchTestPatchName: {Data: []byte(patchTestPatchContent)},
			},
			want: map[string]string{
				patchTestPatchName: patchTestPatchContent,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			transport, client := newPatchTestManifestClient()

			err := registerPatchTestManifests(t, tc.fsys, transport, client)
			if err != nil {
				t.Fatalf("RegisterExtraManifests returned an unexpected error: %v", err)
			}

			if len(transport.createdManifests) != len(tc.want) {
				t.Errorf("registered manifest count = %d, want %d (registered: %v)", len(transport.createdManifests), len(tc.want), createdManifestNames(transport))
			}
			for name, wantContent := range tc.want {
				gotContent, found := transport.createdManifests[name]
				if !found {
					t.Errorf("supported input %q was not registered (silent skip); registered: %v", name, createdManifestNames(transport))
					continue
				}
				if gotContent != wantContent {
					t.Errorf("registered content for %q differs from input\n got: %q\nwant: %q", name, gotContent, wantContent)
				}
			}
		})
	}
}

// TestRegisterExtraManifestsFilenameScope pins the registration filename
// contract: the existing YAML/YML scope plus the patch forms accepted by the
// public CreateManifestParams pattern. Unrelated or API-invalid names must
// remain ignored.
func TestRegisterExtraManifestsFilenameScope(t *testing.T) {
	supported := map[string]string{
		"foo.yaml":                  "yaml content\n",
		"foo.yml":                   "yml content\n",
		"foo.yaml.patch":            patchTestPatchContent,
		"foo.yml.patch":             patchTestPatchContent,
		"foo.yaml.patch_01":         patchTestPatchContent,
		"foo.yml.patch_custom_test": patchTestPatchContent,
		"foo.yaml.patch_":           patchTestPatchContent,
		"foo.yaml.patchcustom":      patchTestPatchContent,
	}
	ignored := []string{
		"unwanted.exe",
		"foo.yxml",
		"foo.json",
		"foo.yaml.patch.bak",
		"foo.yaml.patch_custom.test",
	}

	fsys := fstest.MapFS{}
	for name, content := range supported {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	for _, name := range ignored {
		fsys[name] = &fstest.MapFile{Data: []byte("ignored\n")}
	}

	transport, client := newPatchTestManifestClient()
	err := registerPatchTestManifests(t, fsys, transport, client)
	if err != nil {
		t.Fatalf("RegisterExtraManifests returned an unexpected error: %v", err)
	}

	if len(transport.createdManifests) != len(supported) {
		t.Errorf("registered manifest count = %d, want %d (registered: %v)", len(transport.createdManifests), len(supported), createdManifestNames(transport))
	}
	for name, wantContent := range supported {
		gotContent, found := transport.createdManifests[name]
		if !found {
			t.Errorf("supported input %q was not registered; registered: %v", name, createdManifestNames(transport))
			continue
		}
		if gotContent != wantContent {
			t.Errorf("registered content for %q differs from input\n got: %q\nwant: %q", name, gotContent, wantContent)
		}
	}
	for _, name := range ignored {
		if _, found := transport.createdManifests[name]; found {
			t.Errorf("unsupported input %q must be ignored, but it was registered", name)
		}
	}
}

// TestRegisterExtraManifestsPatchIdempotency verifies that the existing
// filename-based idempotency behavior also applies to patch files.
func TestRegisterExtraManifestsPatchIdempotency(t *testing.T) {
	t.Run("same content is skipped", func(t *testing.T) {
		transport, client := newPatchTestManifestClient()
		transport.existingManifests[patchTestPatchName] = patchTestPatchContent
		fsys := fstest.MapFS{
			patchTestPatchName: {Data: []byte(patchTestPatchContent)},
		}

		err := registerPatchTestManifests(t, fsys, transport, client)
		if err != nil {
			t.Fatalf("RegisterExtraManifests returned an unexpected error: %v", err)
		}
		if len(transport.createdManifests) != 0 {
			t.Errorf("expected no new manifests for identical patch content, got %v", createdManifestNames(transport))
		}
	})

	t.Run("different content returns an error", func(t *testing.T) {
		transport, client := newPatchTestManifestClient()
		transport.existingManifests[patchTestPatchName] = "different patch content\n"
		fsys := fstest.MapFS{
			patchTestPatchName: {Data: []byte(patchTestPatchContent)},
		}

		err := registerPatchTestManifests(t, fsys, transport, client)
		if err == nil {
			t.Fatal("expected an error when the patch content differs, got nil")
		}
		if !strings.Contains(err.Error(), "already exists with different content") {
			t.Errorf("error = %q, want it to contain %q", err.Error(), "already exists with different content")
		}
		if len(transport.createdManifests) != 0 {
			t.Errorf("expected no manifests to be created on conflict, got %v", createdManifestNames(transport))
		}
	})
}

func createdManifestNames(transport *mockManifestTransport) []string {
	names := make([]string, 0, len(transport.createdManifests))
	for name := range transport.createdManifests {
		names = append(names, name)
	}
	return names
}
