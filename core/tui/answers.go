package tui

import (
	"fmt"
	"net/http"
	"reflect"

	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/naming"
)

type (
	// answers collects what is wrong in the answers to the requests of an
	// action, for the errors bar.
	//
	// The bar has one line, where an error replaces the one before: an
	// action refused on many instances is reported once its requests are
	// all sent, with how many failed and what is wrong with the first one.
	answers struct {
		app    *App
		sent   int
		errors []error
	}

	// apiResponse is what a response of the generated client tells of
	// itself, whatever the operation it answers.
	apiResponse interface {
		StatusCode() int
		Status() string
	}

	// checkAnswer takes the two values a request of the client returns.
	checkAnswer func(resp apiResponse, err error)
)

func (t *App) newAnswers() *answers {
	return &answers{app: t}
}

// object checks the answer to a request on an object, or on its instance on
// nodename.
func (a *answers) object(p naming.Path, nodename string) checkAnswer {
	return a.check(func(resp apiResponse, body []byte, err error) error {
		switch {
		case err == nil:
			return commoncmd.ObjectProblemError(p, nodename, resp, body)
		case nodename != "":
			return fmt.Errorf("%s: node %s: %w", p, nodename, err)
		default:
			return fmt.Errorf("%s: %w", p, err)
		}
	})
}

// node checks the answer to a request on a node, or on the cluster, name
// being what the error starts with.
func (a *answers) node(name string) checkAnswer {
	return a.check(func(resp apiResponse, body []byte, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return commoncmd.NodeProblemError(name, resp, body)
	})
}

// check counts a request, and adds the error toError makes of its answer
// when it is no success. A request with no answer comes with an err and no
// response to read.
func (a *answers) check(toError func(resp apiResponse, body []byte, err error) error) checkAnswer {
	return func(resp apiResponse, err error) {
		a.sent++
		switch {
		case err != nil:
			a.errors = append(a.errors, toError(nil, nil, err))
		case resp.StatusCode() < http.StatusOK || resp.StatusCode() >= http.StatusMultipleChoices:
			a.errors = append(a.errors, toError(resp, responseBody(resp), nil))
		}
	}
}

// report shows the errors collected in the errors bar.
func (a *answers) report() {
	switch {
	case len(a.errors) == 0:
	case a.sent == 1:
		a.app.errorf("%s", a.errors[0])
	default:
		a.app.errorf("%d of %d failed, first: %s", len(a.errors), a.sent, a.errors[0])
	}
}

// responseBody returns the body of a response of the generated client, which
// each operation has a type for, with a Body member and no method to read it.
func responseBody(resp apiResponse) []byte {
	v := reflect.Indirect(reflect.ValueOf(resp))
	if v.Kind() != reflect.Struct {
		return nil
	}
	if v = v.FieldByName("Body"); !v.IsValid() {
		return nil
	}
	body, _ := v.Interface().([]byte)
	return body
}
