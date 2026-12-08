//go:generate oapi-codegen --config=codegen_server.yaml ./api.yaml
//go:generate oapi-codegen --config=codegen_type.yaml ./api.yaml
//go:generate oapi-codegen --config=codegen_client.yaml ./api.yaml
//go:generate go run ./internal/genagentinfo ./api.yaml ../../core/agentinfo/api.go

package api

import (
	"fmt"
)

const (
	HeaderGroup        = "OM-Group"
	HeaderLastModified = "OM-Last-Modified"
	HeaderPerm         = "OM-Perm"
	HeaderRelativePath = "OM-relative-path"
	HeaderServedBy     = "OM-Served-By"
	HeaderUser         = "OM-User"

	// HeaderReplayDone is "true" on an events stream sending a ReplayDone
	// event once its replay is written.
	HeaderReplayDone = "OM-Replay-Done"

	// HeaderImageID is the id of the image whose archive is the body
	// of an image save response, in the store of the node sending it,
	// and HeaderPlatform the operating system and the architecture of
	// that node, as "linux/amd64". HeaderImageIDKind is what the id is
	// the digest of, "config" or "manifest": the stores do not all
	// name an image the same.
	HeaderImageID     = "OM-Image-Id"
	HeaderImageIDKind = "OM-Image-Id-Kind"
	HeaderPlatform    = "OM-Platform"

	// HeaderImageGrant is the identities of the credentials the image
	// of an image save response is granted to on the node sending it,
	// separated by a space, and is not set for an image every resource
	// may use: see resource.ImageGrant.
	HeaderImageGrant = "OM-Image-Grant"
)

// AuditEventPreempted names the server-sent event a daemon audit stream ends
// with when another session preempts it.
const AuditEventPreempted = "preempted"

// ProblemTitleHeld is the title of the 409 answering a configuration whose
// resources would hold a value another object's resources hold, told apart
// from the 409 answering the creation of an object that exists.
const ProblemTitleHeld = "Held by another object"

// The kinds of the ConfigAlert a configuration write refused for something
// else than its validation gives, in a dry run or a validation of a draft:
// a keyword the grants of the caller do not allow, a change a resource up
// would leak by, a claim of the namespace overrun, a value another object's
// resources hold, and alt_names of system/sec/cert not naming the nodes.
const (
	ConfigAlertKindDenied       = "denied"
	ConfigAlertKindResourceUp   = "resource up"
	ConfigAlertKindClaimOverrun = "claim overrun"
	ConfigAlertKindHeld         = "held by another object"
	ConfigAlertKindCertNames    = "certificate names"
)

const (
	AliasLocalhost      = "localhost"
	AliasShortLocalhost = "_"
)

func (t OrchestrationQueued) String() (out string) {
	return fmt.Sprint(t.OrchestrationID)
}

func (t Problem) String() (out string) {
	if t.Status >= 300 {
		out += fmt.Sprintf("[%d] ", t.Status)
	}
	out += t.Title
	if t.Detail != "" {
		out += fmt.Sprintf(": %s", t.Detail)
	}
	return
}

// String formats a refused action as a problem, with the id its refusal is
// recorded under.
func (t OrchestrationRefused) String() string {
	out := Problem{Status: t.Status, Title: t.Title, Detail: t.Detail}.String()
	if t.OrchestrationID != nil {
		out += fmt.Sprintf(" (orchestration %s)", t.OrchestrationID)
	}
	return out
}
