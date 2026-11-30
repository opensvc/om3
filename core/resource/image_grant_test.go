package resource

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An image with no grant is every resource's. A pull with the credentials of
// a resource grants the image to them alone, a pull with other ones adds
// them, and a pull with the credentials of the node gives it to every
// resource again. A grant of a former image of the reference grants nothing.
func TestImageGrants(t *testing.T) {
	withVarDir(t)
	image := Pull{Engine: "docker", Image: "registry.example.com/app:1"}
	withA, withB := image, image
	withA.Creds, withB.Creds = "ns1/sec/a", "ns2/sec/b"

	assert.True(t, ImageAllowed(withA, "sha256:1"), "no grant")
	assert.True(t, ImageAllowed(image, "sha256:1"), "no grant")

	require.NoError(t, RecordImagePulled(withA, "sha256:1"))
	assert.True(t, ImageAllowed(withA, "sha256:1"))
	assert.False(t, ImageAllowed(withB, "sha256:1"))
	assert.False(t, ImageAllowed(image, "sha256:1"), "the credentials of the node are other credentials")
	assert.Equal(t, []string{"ns1/sec/a"}, grantsOf(t, withB, "sha256:1"), "the grant is the image's, whoever asks")
	assert.True(t, ImageAllowed(withB, "sha256:2"), "the grant of another image of the reference")
	assert.Nil(t, grantsOf(t, withA, "sha256:2"))

	require.NoError(t, RecordImagePulled(withB, "sha256:1"))
	require.NoError(t, RecordImagePulled(withB, "sha256:1"))
	assert.Equal(t, []string{"ns1/sec/a", "ns2/sec/b"}, grantsOf(t, image, "sha256:1"))

	require.NoError(t, RecordImagePulled(withB, "sha256:3"))
	assert.Equal(t, []string{"ns2/sec/b"}, grantsOf(t, image, "sha256:3"), "a new image starts a new grant")

	require.NoError(t, RecordImagePulled(image, "sha256:3"))
	assert.True(t, ImageAllowed(withA, "sha256:3"), "pulled with the credentials of the node")
	_, ok, err := ReadImageGrant(image)
	assert.NoError(t, err)
	assert.False(t, ok)

	other := withA
	other.Store = "app"
	require.NoError(t, RecordImageGrants(withA, "sha256:4", []string{"ns1/sec/a"}))
	assert.True(t, ImageAllowed(Pull{Engine: "docker", Store: "app", Image: image.Image, Creds: "ns2/sec/b"}, "sha256:4"), "a grant is the one of a store")
	require.NoError(t, RecordImageGrants(other, "sha256:4", nil))
	assert.Equal(t, []string{"ns1/sec/a"}, grantsOf(t, image, "sha256:4"))
}

func grantsOf(t *testing.T, pull Pull, id string) []string {
	t.Helper()
	l, err := ImageGrantsOf(pull, id)
	require.NoError(t, err)
	return l
}

// A grant that can not be read grants the image to no one: a resource pulls
// it again, and the pull records the grant anew.
func TestAnUnreadableGrantIsNoOnes(t *testing.T) {
	withVarDir(t)
	image := Pull{Engine: "docker", Image: "registry.example.com/app:1"}
	withA := image
	withA.Creds = "ns1/sec/a"
	require.NoError(t, RecordImagePulled(withA, "sha256:1"))
	require.NoError(t, os.WriteFile(imageGrantFile(image), []byte("{"), 0o600))
	_, err := ImageGrantsOf(image, "sha256:1")
	assert.Error(t, err)
	assert.False(t, ImageAllowed(withA, "sha256:1"))
	assert.False(t, ImageAllowed(image, "sha256:1"), "nor every resource's")

	require.NoError(t, RecordImagePulled(withA, "sha256:1"))
	assert.True(t, ImageAllowed(withA, "sha256:1"), "pulled again")
	assert.False(t, ImageAllowed(Pull{Engine: "docker", Image: image.Image, Creds: "ns2/sec/b"}, "sha256:1"))
}
