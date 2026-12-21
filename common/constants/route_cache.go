package constants

const (
	RouteCacheMetadataVersion   = "v1"
	RouteCacheMetadataNamespace = "wso2.route_cache." + RouteCacheMetadataVersion
	MaxRouteCacheMetadataBytes  = 2048

	// Envoy's ext_proc uses the expression as the key for its evaluated attribute.
	ExtProcRouteCacheHeaders = "'" + RouteCacheMetadataNamespace + "' in xds.route_metadata.filter_metadata && " +
		"xds.route_metadata.filter_metadata['" + RouteCacheMetadataNamespace + "'].fixed_cluster ? " +
		"xds.virtual_host_metadata.filter_metadata['" + RouteCacheMetadataNamespace + "'].match_headers : ''"
)
