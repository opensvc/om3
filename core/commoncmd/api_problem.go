package commoncmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xerrors"
	"github.com/opensvc/om3/v3/daemon/api"
)

// objectProblemError returns the error of the answer of the daemon to a
// request on the object p, which is no success, for a user to read:
// "<path>: <detail>", with "node <nodename>: " before the detail when the
// request was for one node.
//
// The detail of the problem answered says what is wrong. Its title, the
// operation that failed, is printed only for a problem with no detail, and
// the text of the status for an answer that is no problem. Nothing is
// logged: ox does not set the level of the global logger, so a debug line
// would print for every problem. The path is not repeated before a detail
// naming it.
//
// An object no node holds, answered 404 "Not found", is an
// xerrors.ObjectNotFound, for the command to exit as it does for an object
// its selection does not find.
func objectProblemError(p naming.Path, nodename string, resp apiResponse, body []byte) error {
	var problem api.Problem
	_ = json.Unmarshal(body, &problem)
	status := resp.StatusCode()
	if status == http.StatusNotFound && nodename == "" && strings.EqualFold(problem.Title, "not found") {
		return fmt.Errorf("%s: %w", p, xerrors.ObjectNotFound)
	}
	text := problem.Detail
	if text == "" {
		text = problem.Title
	}
	if text == "" {
		text = http.StatusText(status)
	}
	if text == "" {
		text = "unexpected response: " + resp.Status()
	}
	if nodename != "" {
		text = "node " + nodename + ": " + text
	}
	if strings.Contains(problem.Detail, p.String()) {
		return fmt.Errorf("%s", text)
	}
	return fmt.Errorf("%s: %s", p, text)
}
