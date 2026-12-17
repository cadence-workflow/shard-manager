package metricsconstants

const (
	// RequestAffinityRequests counts requests by how the inbound middleware routed them.
	RequestAffinityRequests = "shard_distributor_request_affinity_requests"

	// Tag names
	RouteTagName = "route"

	// Tag values for RouteTagName
	RouteOwner             = "owner"                   // served here as the owner, and counted
	RouteOwnerNotCounted   = "owner_not_counted"       // served here as the owner, but the executor has no processor for the shard
	RouteForwarded         = "forwarded"               // sent to the owner
	RouteAlreadyForwarded  = "already_forwarded"       // forwarded here, but ownership moved meanwhile
	RouteMalformedForward  = "malformed_forward_count" // the forwarded header holds no valid count
	RouteOwnerLookupFailed = "owner_lookup_failed"
	RouteNoShardKey        = "no_shard_key"
	RouteNotReady          = "not_ready" // the spectator has no state for the namespace
	RouteOtherAPI          = "other_api" // the procedure belongs to an API the middleware does not route
)
