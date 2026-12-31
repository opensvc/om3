package commoncmd

import (
	"math/big"
	"strings"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/util/sizeconv"
	"github.com/opensvc/om3/v3/util/unstructured"
)

// NetworkListOutput is the columns of a network listing.
const NetworkListOutput = "tab=NETWORK:name|ref,OBJECT:path,TYPE:type,CIDR:network,SIZE:size,USED:used,FREE:free,ERRORS:errors|error"

// NetworkViews returns the networks as a listing shows them: the counts of
// addresses, which the api sends as numbers too large for an int, in the
// compact units, and the reasons a network is not set up, as its ranges
// overlapping another's, joined.
func NetworkViews(items api.NetworkItems) unstructured.List {
	toFloat := func(bi big.Int) float64 {
		f, _ := bi.Float64()
		return f
	}
	views := make(unstructured.List, len(items))
	for i, network := range items {
		var errs string
		if network.Errors != nil {
			errs = strings.Join(*network.Errors, "; ")
		}
		views[i] = map[string]any{
			"name":    network.Name,
			"path":    network.Path,
			"type":    network.Type,
			"network": network.Network,
			"size":    sizeconv.BSizeCompact(toFloat(network.Size)),
			"used":    sizeconv.BSizeCompact(toFloat(network.Used)),
			"free":    sizeconv.BSizeCompact(toFloat(network.Free)),
			"errors":  errs,
		}
	}
	return views
}
