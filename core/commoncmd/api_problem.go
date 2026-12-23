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

// ObjectProblemError returns the error of the answer of the daemon to a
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
func ObjectProblemError(p naming.Path, nodename string, resp apiResponse, body []byte) error {
	var problem api.Problem
	_ = json.Unmarshal(body, &problem)
	status := resp.StatusCode()
	if status == http.StatusNotFound && nodename == "" && strings.EqualFold(problem.Title, "not found") {
		return fmt.Errorf("%s: %w", p, xerrors.ObjectNotFound)
	}
	text := problemText(problem, resp)
	if nodename != "" {
		text = "node " + nodename + ": " + text
	}
	if strings.Contains(problem.Detail, p.String()) {
		return fmt.Errorf("%s", text)
	}
	return fmt.Errorf("%s: %s", p, text)
}

// problemText returns what an answer of the daemon that is no success says
// is wrong: the detail of the problem, its title for a problem with no
// detail, and the text of the status for an answer that is no problem.
func problemText(problem api.Problem, resp apiResponse) string {
	text := problem.Detail
	if text == "" {
		text = problem.Title
	}
	if text == "" {
		text = http.StatusText(resp.StatusCode())
	}
	if text == "" {
		text = "unexpected response: " + resp.Status()
	}
	return text
}

// nodeProblemText returns what is wrong in the answer of the daemon to a
// request on a node, which is no success, as ObjectProblemError does for an
// object, with no node name: a result table says the node in its own column.
func nodeProblemText(resp apiResponse, body []byte) string {
	var problem api.Problem
	_ = json.Unmarshal(body, &problem)
	return problemText(problem, resp)
}

// NodeProblemError returns the error of the answer of the daemon to a
// request on the node nodename, which is no success, for a user to read:
// "<nodename>: <detail>". Nothing is logged, as in ObjectProblemError. The
// node is not repeated before a detail starting with its name.
func NodeProblemError(nodename string, resp apiResponse, body []byte) error {
	text := nodeProblemText(resp, body)
	if strings.HasPrefix(text, nodename+": ") {
		return fmt.Errorf("%s", text)
	}
	return fmt.Errorf("%s: %s", nodename, text)
}
