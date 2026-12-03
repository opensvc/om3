package datarecv

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
)

// A usr key is the password or the certificate private key of a user, which
// authenticate as that user: installed with the mode of a sec key unless the
// perm keyword says otherwise.
func TestAUsrKeyIsInstalledAsSecretAsASecKey(t *testing.T) {
	recv := &DataRecv{}
	assert.Equal(t, defaultSecPerm, recv.getPerm(naming.KindUsr))
	assert.Equal(t, defaultSecPerm, recv.getPerm(naming.KindSec))
	assert.Equal(t, defaultPerm, recv.getPerm(naming.KindCfg))
}
