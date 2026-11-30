package object

import (
	"github.com/opensvc/om3/v3/util/httppolicy"
	"github.com/opensvc/om3/v3/util/key"
	"github.com/opensvc/om3/v3/util/uri"
)

func init() {
	uri.PolicyRules = policyRules
}

// policyRules returns the source and the endpoint rules the configuration of
// the node writes before the default ones, the node configuration replacing
// the cluster one where both set a keyword.
func policyRules() (string, string) {
	node, err := NewNode(WithVolatile(true))
	if err != nil {
		return "", ""
	}
	cfg := node.MergedConfig()
	return cfg.GetString(key.New("node", "source_rules")), cfg.GetString(key.New("node", "endpoint_rules"))
}

// validSourceRules refuses a value of node.source_rules that does not parse.
func validSourceRules(value string) error {
	_, err := httppolicy.ParseSources(httppolicy.SourcesKeyword, value)
	return err
}

// validEndpointRules refuses a value of node.endpoint_rules that does not
// parse.
func validEndpointRules(value string) error {
	_, err := httppolicy.ParseEndpoints(httppolicy.EndpointsKeyword, value)
	return err
}
