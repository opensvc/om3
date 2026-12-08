package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The path form routes to the command of the kind its selector selects:
// "om system/network/* ip list" to "om network ip list -s system/network/*",
// as "om system/network/backend1 ip list" does, and to the any command when
// the selector selects objects of no one kind.
func TestGuessSubsystem(t *testing.T) {
	for selector, want := range map[string]string{
		"system/network/backend1":  "network",
		"system/network/*":         "network",
		"*/network/*":              "network",
		"system/network/back*":     "network",
		"test/svc/s1":              "svc",
		"test/svc/*,prod/svc/*":    "svc",
		"test/svc/*+app=web":       "svc",
		"test/svc/*,test/vol/*":    "any",
		"test/*/*":                 "any",
		"*":                        "any",
		"test/svc/*+test/vol/*":    "any",
		"system/network/*,label=x": "any",
		// A negation alone excludes from the objects of every kind.
		"!system/network/*":                   "any",
		"!test/svc/s1":                        "any",
		"test/svc/*,!test/svc/s1":             "any",
		"test/svc/*+!test/svc/s1":             "svc",
		"test/svc/*+!test/vol/v1":             "svc",
		"system/network/*+!system/network/lo": "network",
		// A listing of networks, pools, stores, arrays or switches
		// evaluates no filter on the configuration.
		"system/network/*+network=10.0.0.0/8":  "any",
		"system/pool/*+type=zpool":             "any",
		"system/network/*+!network=10.0.0.0/8": "any",
	} {
		assert.Equal(t, want, GuessSubsystem(selector), selector)
	}
}
