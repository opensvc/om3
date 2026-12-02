package manifest

var (
	ContextObjectPath = Context{
		Key:  "path",
		Attr: "Path",
		Ref:  "object.path",
	}
	ContextEncapNodes = Context{
		Key:  "encapnodes",
		Attr: "EncapNodes",
		Ref:  "object.encapnodes",
	}
	ContextDRPNodes = Context{
		Key:  "drpnodes",
		Attr: "DRPNodes",
		Ref:  "object.drpnodes",
	}
	ContextNodes = Context{
		Key:  "nodes",
		Attr: "Nodes",
		Ref:  "object.nodes",
	}
	ContextObjectFQDN = Context{
		Key:  "object_fqdn",
		Attr: "ObjectFQDN",
		Ref:  "object.fqdn",
	}
	ContextObjectDomain = Context{
		Key:  "object_domain",
		Attr: "ObjectDomain",
		Ref:  "object.domain",
	}
	// ContextObjectDNSFQDN is the name the cluster nameservers publish the
	// object under, in the cluster zone, where ContextObjectFQDN keeps the
	// cluster name.
	ContextObjectDNSFQDN = Context{
		Key:  "object_dns_fqdn",
		Attr: "ObjectDNSFQDN",
		Ref:  "object.dns_fqdn",
	}
	// ContextObjectDNSDomain is the domain of ContextObjectDNSFQDN.
	ContextObjectDNSDomain = Context{
		Key:  "object_dns_domain",
		Attr: "ObjectDNSDomain",
		Ref:  "object.dns_domain",
	}
	ContextObjectID = Context{
		Key:  "objectID",
		Attr: "ObjectID",
		Ref:  "object.id",
	}
	ContextObjectParents = Context{
		Key:  "object_parents",
		Attr: "ObjectParents",
		Ref:  "object.parents",
	}
	ContextDNS = Context{
		Key:  "dns",
		Attr: "DNS",
		Ref:  "node.dns",
	}
	ContextPeers = Context{
		Key:  "peers",
		Attr: "Peers",
		Ref:  "object.peers",
	}
	ContextTopology = Context{
		Key:  "topology",
		Attr: "Topology",
		Ref:  "object.topology",
	}
	ContextObjectEnv = Context{
		Key:  "object_env",
		Attr: "ObjectEnv",
		Ref:  "object.env",
	}
	ContextNodeEnv = Context{
		Key:  "node_env",
		Attr: "NodeEnv",
		Ref:  "node.env",
	}
	ContextCNIPlugins = Context{
		Key:  "cni_plugins",
		Attr: "CNIPlugins",
		Ref:  "cni.plugins",
	}
	ContextCNIConfig = Context{
		Key:  "cni_config",
		Attr: "CNIConfig",
		Ref:  "cni.config",
	}
)
