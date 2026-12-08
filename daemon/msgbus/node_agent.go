package msgbus

import "github.com/opensvc/om3/v3/util/pubsub"

// onNodeAgentUpdated updates .cluster.node.<node>.agent
func (data *ClusterData) onNodeAgentUpdated(m *NodeAgentUpdated) {
	v := data.Cluster.Node[m.Node]
	if v.Agent == m.Value {
		return
	}
	v.Agent = m.Value
	data.Cluster.Node[m.Node] = v
}

func (data *ClusterData) nodeAgentUpdated(labels pubsub.Labels) ([]any, error) {
	l := make([]any, 0)
	if nodename := labels["node"]; nodename != "" {
		if nodeData, ok := data.Cluster.Node[nodename]; ok {
			l = append(l, &NodeAgentUpdated{
				Msg: pubsub.Msg{
					Labels: pubsub.NewLabels("node", nodename, "from", "cache"),
				},
				Node:  nodename,
				Value: nodeData.Agent,
			})
		}
	} else {
		for nodename, nodeData := range data.Cluster.Node {
			l = append(l, &NodeAgentUpdated{
				Msg: pubsub.Msg{
					Labels: pubsub.NewLabels("node", nodename, "from", "cache"),
				},
				Node:  nodename,
				Value: nodeData.Agent,
			})
		}
	}
	return l, nil
}
