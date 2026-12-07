package constants

const (
	// AnnotationProjectID is the domain-prefixed annotation key for project identity on API resources.
	AnnotationProjectID = "gateway.api-platform.wso2.com/project-id"
	// DeprecatedLabelProjectID is the bare label key for project identity (deprecated; use AnnotationProjectID).
	DeprecatedLabelProjectID = "project-id"
	// AnnotationArtifactID is the annotation key that pins the artifact UUID on an API resource.
	// When present and no UUID is provided externally, the gateway controller uses this value instead of generating one.
	AnnotationArtifactID = "gateway.api-platform.wso2.com/artifact-id"
	// AnnotationBudgetKey names what a budget's spend is counted under; a budget without it
	// counts under its name.
	AnnotationBudgetKey = "gateway.api-platform.choreolabs.com/budget-key"
	// AnnotationAgentID names the agent of an agent's hidden LLM proxy, set by the control
	// plane beside the proxy's project-id annotation. The budget system policy on that
	// route matches agent budget consumers by it.
	AnnotationAgentID = "gateway.api-platform.choreolabs.com/agent-id"
	// AnnotationEnvironmentID names the environment an artifact is deployed to, set by the
	// control plane beside the project-id annotation. It reaches the policy engine as
	// SharedContext.EnvironmentID, the way the project does.
	AnnotationEnvironmentID = "gateway.api-platform.choreolabs.com/environment-id"
)

const (
	// AuthorizationHeader is the HTTP header for authorization
	AuthorizationHeader = "Authorization"
	// BearerPrefix is the prefix for Bearer tokens in the Authorization header
	BearerPrefix = "Bearer "
	// BasicPrefix is the prefix for Basic auth in the Authorization header
	BasicPrefix = "Basic "
	// AuthzSkipKey is the context key to indicate to skip
	AuthzSkipKey = "skip_authz"
	// AuthContextKey is the context key for packed authentication context
	AuthContextKey = "auth_context"
)

const (
	// Server Header manipulation strategies for HCM Listener
	APPEND_IF_ABSENT = "APPEND_IF_ABSENT"
	OVERWRITE        = "OVERWRITE"
	PASS_THROUGH     = "PASS_THROUGH"

	// ServerName for HCM listener in Gateway
	ServerName = "WSO2 API Platform"
)

const (
	// PathWithEscapedSlashesAction options for the HCM listener.
	KEEP_UNCHANGED        = "KEEP_UNCHANGED"
	REJECT_REQUEST        = "REJECT_REQUEST"
	UNESCAPE_AND_REDIRECT = "UNESCAPE_AND_REDIRECT"
	UNESCAPE_AND_FORWARD  = "UNESCAPE_AND_FORWARD"
)
