package daemonapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clusternode"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/daemonauth"
	"github.com/opensvc/om3/v3/daemon/daemonsubsystem"
	"github.com/opensvc/om3/v3/util/funcopt"
)

// peerErrCause returns the error of a request to a peer without its URL.
// The client of the peer returns a *url.Error, whose text holds the URL
// with its query string, and a query string can hold a secret: a value of
// the env or set parameters. peerErrCause keeps the method and the cause,
// for example a refused connection, no route to the host, or a timeout.
func peerErrCause(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	return err
}

func (a *DaemonAPI) proxy(ctx echo.Context, nodename string, fn func(*client.T) (*http.Response, error)) error {
	return a.proxyOr(ctx, nodename, fn, nil)
}

// proxyWaiting is proxy for a request the peer holds for wait, when set: the
// peer answers once the wait ends, later than a client allows an answer by
// default, and an orchestration or an exec waited for longer than that was
// answered a 500 while it ran on. The request of the caller bounds it instead.
func (a *DaemonAPI) proxyWaiting(ctx echo.Context, nodename string, wait *string, fn func(*client.T) (*http.Response, error)) error {
	var opts []funcopt.O
	if wait != nil && *wait != "" {
		opts = append(opts, client.WithTimeout(0))
	}
	return a.proxyWith(ctx, nodename, fn, nil, opts...)
}

// proxyOr is proxy, with onErr answering a request the peer did not answer,
// in place of the internal error proxy answers.
func (a *DaemonAPI) proxyOr(ctx echo.Context, nodename string, fn func(*client.T) (*http.Response, error), onErr func(error) error) error {
	return a.proxyWith(ctx, nodename, fn, onErr)
}

// proxyWith is proxyOr, with options of the client of the peer.
func (a *DaemonAPI) proxyWith(ctx echo.Context, nodename string, fn func(*client.T) (*http.Response, error), onErr func(error) error, opts ...funcopt.O) error {
	if data := node.StatusData.GetByNode(nodename); data == nil {
		return JSONProblemf(ctx, http.StatusNotFound, "node status data not found", "%s", nodename)
	}
	GetLogger(ctx).Tracef("create proxy client for %s", nodename)
	c, err := a.newProxyClient(ctx, nodename, opts...)
	if err != nil {
		GetLogger(ctx).Errorf("create proxy client for %s: %s", nodename, err)
		return JSONProblemf(ctx, http.StatusInternalServerError, "New client", "%s: %s", nodename, err)
	} else if !clusternode.Has(nodename) {
		return JSONProblemf(ctx, http.StatusBadRequest, "Invalid nodename", "field 'nodename' with value '%s' is not a cluster node", nodename)
	}
	if resp, err := fn(c); err != nil && onErr != nil {
		return onErr(err)
	} else if err != nil {
		// Log why the request to the peer failed. The client of the request
		// gets only the problem in the answer: without this log, the journal
		// of this node keeps no trace of the failure, for example when the
		// peer is unreachable for a moment while its network comes back.
		GetLogger(ctx).Warnf("request peer %s: %s", nodename, peerErrCause(err))
		return JSONProblemf(ctx, http.StatusInternalServerError, "Request peer", "%s: %s", nodename, err)
	} else {
		for key, values := range resp.Header {
			for _, v := range values {
				ctx.Response().Header().Add(key, v)
			}
		}
		return ctx.Stream(resp.StatusCode, resp.Header.Get("Content-Type"), resp.Body)
	}
}

func (a *DaemonAPI) newProxyClient(ctx echo.Context, nodename string, opts ...funcopt.O) (*client.T, error) {
	options := []funcopt.O{
		client.WithURL(daemonsubsystem.PeerURL(nodename)),
		client.WithServerName(nodename),
	}
	tkDuration := 5 * time.Second
	authHeader := ctx.Request().Header.Get("authorization")
	if authHeader != "" {
		options = append(options, client.WithAuthorization(authHeader))
	} else {
		strategy := strategyFromContext(ctx)
		switch strategy {
		case daemonauth.StrategyUX, daemonauth.StrategyUXUser, daemonauth.StrategyVsock, daemonauth.StrategyX509:
			username := userFromContext(ctx).Username
			grantL := grantsFromContext(ctx).AsStringList()
			GetLogger(ctx).Tracef("create proxy client token for %s@%s with grants %s", username, nodename, grantL)
			tk, err := a.createAccessTokenWithGrants(username, tkDuration, daemonauth.TkUseProxy, grantL)
			if err != nil {
				return nil, fmt.Errorf("proxy abort: can't create token for %s with grants %s: %w", username, grantL, err)
			}
			options = append(options, client.WithBearer(tk.AccessToken))
		}
	}
	options = append(options, opts...)
	return client.New(options...)
}
