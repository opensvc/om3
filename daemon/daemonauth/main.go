package daemonauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/opensvc/om3/v3/daemon/daemonlogctx"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
	"github.com/opensvc/om3/v3/util/pubsub"
)

type (
	// AllStrategieser defines interfaces that allows all strategies
	AllStrategieser interface {
		ListenAddresser
		JWTFiler
		X509CACertFiler
		UserGranter
	}
	contextKey int

	// Info is what a strategy returns when it accepts a request: the
	// identity the rest of the daemon works with, and how it was
	// established.
	//
	// The grants are the ones the credential carries, not the ones the
	// user has: a token can be issued for a subset of its owner's grants,
	// and that subset is what is here.
	Info struct {
		// Username is who the request is from, as the rbac and the audit
		// trail name them.
		Username string

		// Strategy is the name of the strategy that accepted the
		// request, one of the Strategy* constants.
		Strategy string

		// Issuer is the node or the openid provider that issued the
		// credential, empty when it was not issued by anyone.
		Issuer string

		// TokenUse tells an access token from a refresh token from a
		// proxy token. It is empty for everything that is not a token.
		TokenUse string

		// Grants are the rbac grants the request is allowed to use.
		Grants []string
	}

	// Strategy authenticates a request, or explains why it will not.
	//
	// A strategy that does not recognize the credential a request carries
	// must return an error rather than an anonymous Info: the union tries
	// the next strategy on error, and stops at the first success.
	Strategy interface {
		Authenticate(ctx context.Context, r *http.Request) (*Info, error)
	}

	// Union is the chain of strategies the listener authenticates with.
	Union []Strategy

	StrategyManager struct {
		Mutex sync.RWMutex
		Value Union
	}
)

// AuthenticateRequest returns the Info of the first strategy that accepts
// r. When none does, it returns what each of them had to say, because
// which one was supposed to work is the caller's business, not ours: a
// client sending a bearer token learns nothing from the basic auth
// strategy saying the request has no basic auth header.
func (u Union) AuthenticateRequest(r *http.Request) (*Info, error) {
	// errors.Join of nothing is nil, and a nil error here would say the
	// request is authenticated as nobody.
	if len(u) == 0 {
		return nil, fmt.Errorf("no authentication strategy is initialized")
	}
	errs := make([]error, 0, len(u))
	for _, s := range u {
		info, err := s.Authenticate(r.Context(), r)
		if err == nil {
			return info, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// Challenge returns the WWW-Authenticate value of the 401 answering r, which
// AuthenticateRequest refused with err, as RFC 6750 words it.
//
// A request without a bearer token is told the scheme alone, without an
// error code. A bearer token refused is an invalid_token, and the
// description says when it is expired: a token is said expired only once
// its signature is verified, so a client learns nothing from it it did not
// sign itself, and a node knows its token was spent before the peer read
// it, not that the peer does not trust it.
//
// The Basic scheme the listener also accepts is not offered: a browser
// would answer it with its login dialog.
func Challenge(r *http.Request, err error) string {
	if _, e := bearerToken(r); e != nil {
		return "Bearer"
	}
	if errors.Is(err, jwt.ErrTokenExpired) {
		return `Bearer error="invalid_token", error_description="the token is expired"`
	}
	return `Bearer error="invalid_token"`
}

var (
	// Strategies is the chain the listener authenticates with. It is
	// replaced, not mutated, when the auth configuration changes.
	Strategies = &StrategyManager{}

	discoverOpenIDTimeout = time.Second

	// authRefreshInterval defines the duration between periodic authentication strategy refresh operations.
	authRefreshInterval = 30 * 24 * time.Hour

	// refreshC asks the strategies routine to initialize them again.
	refreshC = make(chan struct{}, 1)
)

// RefreshStrategies initializes the authentication strategies again, as when
// the files of the cluster authorities they read changed: the x509 strategy
// verifies the client certificates with the certificates of the cluster
// authorities, which an expired one would refuse, and the jwt one signs and
// verifies the tokens with the key of the cluster ca.
func RefreshStrategies() {
	select {
	case refreshC <- struct{}{}:
	default:
	}
}

var (
	// authCache is shared by the strategies that would otherwise redo an
	// expensive check per request. initStategies replaces it, so a
	// strategy refresh forgets what the previous configuration accepted.
	authCache = newCache()

	jwtCreatorContextKey contextKey = 1
)

const (
	StrategyPublic    = "public"
	StrategyUX        = "ux"
	StrategyUXUser    = "uxuser"
	StrategyJWT       = "jwt"
	StrategyJWTOpenID = "jwt-openid"
	StrategyUser      = "user"
	StrategyVsock     = "vsock"
	StrategyX509      = "x509"
)

func ContextWithJWTCreator(ctx context.Context) context.Context {
	return context.WithValue(ctx, jwtCreatorContextKey, &JWTCreator{})
}

func JWTCreatorFromContext(ctx context.Context) *JWTCreator {
	return ctx.Value(jwtCreatorContextKey).(*JWTCreator)
}

func Start(ctx context.Context, authCfg any) error {
	log := plog.NewLogger(daemonlogctx.Logger(ctx)).WithPrefix("daemon: auth: ").Attr("pkg", "daemon/auth")
	signature := func(i any) string {
		cfg, ok := i.(OpenIDSettings)
		if !ok {
			return ""
		}
		return fmt.Sprintf("%s-%s", cfg.OpenIDIssuer(), cfg.OpenIDClientID())
	}

	currentSetting := signature(authCfg)

	s, err := initStategies(ctx, authCfg)
	if err != nil {
		return err
	}
	Strategies.setStrategy(s)
	sub := pubsub.SubFromContext(ctx, "daemon.auth")
	sub.AddFilter(&msgbus.AuditStart{})
	sub.AddFilter(&msgbus.AuditStop{})
	sub.AddFilter(&msgbus.ClusterConfigUpdated{}, pubsub.Label{"node", hostname.Hostname()})
	sub.Start()

	go func() {
		defer func() { _ = sub.Stop() }()
		log.Infof("starting authentication strategies routine from %s", currentSetting)

		ticker := time.NewTicker(authRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Infof("stopping authentication strategies routine")
				return
			case <-ticker.C:
				if currentSetting != "" {
					log.Infof("listener auth config refreshing strategies")
					s, err := initStategies(ctx, authCfg)
					if err != nil {
						log.Errorf("failed to refresh authentication strategies: %s", err)
					} else {
						Strategies.setStrategy(s)
					}
				}
			case <-refreshC:
				log.Infof("cluster authorities changed, refresh authentication strategies")
				s, err := initStategies(ctx, authCfg)
				if err != nil {
					log.Errorf("failed to refresh authentication strategies: %s", err)
				} else {
					Strategies.setStrategy(s)
				}
			case i := <-sub.C:
				switch c := i.(type) {
				case *msgbus.AuditStart:
					log.HandleAuditStart(c.Q, c.Subsystems, "daemonauth")
				case *msgbus.AuditStop:
					log.HandleAuditStop(c.Q, c.Subsystems, "daemonauth")
				case *msgbus.ClusterConfigUpdated:
					newSetting := signature(authCfg)
					if newSetting != currentSetting {
						log.Infof("listener setting changed, refresh authentication strategies")
						s, err := initStategies(ctx, authCfg)
						if err != nil {
							log.Errorf("failed to refresh authentication strategies: %s", err)
						} else {
							Strategies.setStrategy(s)
							currentSetting = newSetting
							ticker.Reset(authRefreshInterval)
						}
					}
				}
			}
		}
	}()

	return nil
}

// to enable all strategies, i has to implement AllStrategieser
func initStategies(ctx context.Context, i any) (Union, error) {
	authCache = newCache()
	log := plog.NewLogger(daemonlogctx.Logger(ctx)).WithPrefix("daemon: auth: ").Attr("pkg", "daemon/auth")
	l := make(Union, 0)
	for _, fn := range []func(ctx context.Context, i interface{}) (string, Strategy, error){
		initUX,
		initVsock,
		initUXUser,
		initJWT,
		initJWTOpenID,
		initBasicUser,
		initX509,
		initClusterCert,
	} {
		name, s, err := fn(ctx, i)
		if err != nil {
			log.Warnf("ignored authentication strategy %s: %s", name, err)
		} else if s != nil {
			log.Infof("initialized authentication strategy %s", name)
			if name == "jwt" {
				log.Infof("jwt verify key sig: %s", jwtVerifyKeySign)
			}
			l = append(l, s)
		}
	}
	return l, nil
}

func (m *StrategyManager) setStrategy(s Union) {
	m.Mutex.Lock()
	defer m.Mutex.Unlock()
	m.Value = s
}
