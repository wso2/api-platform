# Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Python SDK types for `apip_sdk_core.policy.v1alpha2`."""

from __future__ import annotations

import copy
from collections.abc import Iterable, Iterator, Mapping
from dataclasses import dataclass, field
from typing import Any
from datetime import datetime
from enum import Enum
from typing import Any, Callable

from .actions import FaultDetails


class HeaderProcessingMode(Enum):
    SKIP = "SKIP"
    PROCESS = "PROCESS"


class BodyProcessingMode(Enum):
    SKIP = "SKIP"
    BUFFER = "BUFFER"
    STREAM = "STREAM"


class ExecutionPhase(Enum):
    REQUEST_HEADERS = "request_headers"
    REQUEST_BODY = "request_body"
    RESPONSE_HEADERS = "response_headers"
    RESPONSE_BODY = "response_body"
    NEEDS_MORE_REQUEST_DATA = "needs_more_request_data"
    REQUEST_BODY_CHUNK = "request_body_chunk"
    NEEDS_MORE_RESPONSE_DATA = "needs_more_response_data"
    RESPONSE_BODY_CHUNK = "response_body_chunk"
    CANCEL = "cancel"
    FAULT = "fault"


@dataclass(slots=True)
class ProcessingMode:
    request_header_mode: HeaderProcessingMode = HeaderProcessingMode.SKIP
    request_body_mode: BodyProcessingMode = BodyProcessingMode.SKIP
    response_header_mode: HeaderProcessingMode = HeaderProcessingMode.SKIP
    response_body_mode: BodyProcessingMode = BodyProcessingMode.SKIP


class Headers:
    """Read-only multi-value header wrapper."""

    def __init__(self, values: Mapping[str, Iterable[str]] | None = None):
        normalized: dict[str, tuple[str, ...]] = {}
        for name, header_values in (values or {}).items():
            normalized[name.lower()] = tuple(header_values)
        self._values = normalized

    def get(self, name: str) -> list[str]:
        """Return all values for the given header name."""
        return list(self._values.get(name.lower(), ()))

    def has(self, name: str) -> bool:
        """Return true when the header exists."""
        return name.lower() in self._values

    def get_all(self) -> dict[str, list[str]]:
        """Return a defensive copy of all headers."""
        return {name: list(values) for name, values in self._values.items()}

    def iterate(self) -> Iterator[tuple[str, list[str]]]:
        """Yield `(name, values)` pairs using defensive copies."""
        for name, values in self._values.items():
            yield name, list(values)

    def __iter__(self) -> Iterator[str]:
        return iter(self._values)

    def __len__(self) -> int:
        return len(self._values)


class CallerType(str, Enum):
    """The kind of party behind a request. Mirrors Go ``policy.CallerType``.

    A ``str`` subclass, so ``caller.acting_type == "agent"`` works. A value the gateway does
    not know, or an empty one, reads as ``UNKNOWN``.
    """

    USER = "user"
    AGENT = "agent"
    APPLICATION = "application"
    UNKNOWN = "unknown"

    def __str__(self) -> str:
        return self.value

    @classmethod
    def _missing_(cls, value: object) -> "CallerType":
        return cls.UNKNOWN


class TypeSource(str, Enum):
    """Where a party's type came from: where, not how far to trust it. Mirrors Go
    ``policy.TypeSource``. An unknown or empty value reads as ``NONE``."""

    CLAIM = "claim"
    LOOKUP = "lookup"
    LOOKUP_NOT_FOUND = "lookup_not_found"
    NONE = "none"

    def __str__(self) -> str:
        return self.value

    @classmethod
    def _missing_(cls, value: object) -> "TypeSource":
        return cls.NONE


class LookupOutcome(str, Enum):
    """The result of a registry lookup for one party. ``NONE`` (the empty string) means no lookup
    was attempted. Mirrors Go ``policy.LookupOutcome``."""

    NONE = ""
    HIT = "hit"
    FETCHED = "fetched"
    NOT_FOUND = "not_found"
    ERROR = "error"
    TIMEOUT = "timeout"
    SHED = "shed"
    BREAKER_OPEN = "breaker_open"
    SKIPPED_EXTERNAL = "skipped_external"
    SKIPPED_NO_ISSUER = "skipped_no_issuer"
    DISABLED = "disabled"

    def __str__(self) -> str:
        return self.value


class Delegation(str, Enum):
    """How a call was delegated, and so how far its chain can be trusted. Mirrors Go
    ``policy.Delegation``."""

    DIRECT = "direct"
    DELEGATED = "delegated"
    SYNTHESISED = "synthesised"
    TRUNCATED = "truncated"
    MALFORMED = "malformed"

    def __str__(self) -> str:
        return self.value


@dataclass(slots=True)
class ActorInfo:
    """One party of a delegation chain (RFC 8693 ``act``). Mirrors Go ``policy.ActorInfo``."""

    subject: str = ""
    issuer: str = ""
    client_id: str = ""
    type: CallerType = CallerType.UNKNOWN
    type_source: TypeSource = TypeSource.NONE
    external: bool = False
    malformed: bool = False
    synthesised: bool = False
    lookup: LookupOutcome = LookupOutcome.NONE


@dataclass(slots=True)
class CallerContext:
    """The caller: the parties behind the request. That is the subject (whom the token is about)
    and, when someone acts for the subject, the actor and any earlier actors.

    Set by the authenticating policy (jwt-auth, opaque-token-auth, mcp-auth) on the auth layer it
    authenticates. Read it with :func:`resolve_caller`. Fields are the facts the authentication
    policy established; properties work values out from them. Mirrors Go ``policy.CallerContext``.
    """

    subject: str = ""
    issuer: str = ""
    subject_type: CallerType = CallerType.UNKNOWN
    subject_type_source: TypeSource = TypeSource.NONE
    actor: ActorInfo | None = None
    actor_chain: list[ActorInfo] = field(default_factory=list)
    delegated: bool = False
    delegation_depth: int = 0
    chain_truncated: bool = False
    external_in_chain: bool = False
    trust_tier: str = ""
    key_manager: str = ""
    subject_lookup: LookupOutcome = LookupOutcome.NONE

    @property
    def acting_type(self) -> CallerType:
        """The type of the party making the call: the actor's type when someone acts for the
        subject, otherwise the subject's. Always one of the four values."""
        return CallerType(self.actor.type if self.actor is not None else self.subject_type)

    @property
    def agent(self) -> str:
        """The id of the agent in the request, or ``""``: the actor's id when the actor is an
        agent, otherwise the subject's id when the subject is an agent. To ask whether an agent
        is making the call, compare :attr:`acting_type` with ``CallerType.AGENT`` instead."""
        if self.actor is not None and self.actor.type == CallerType.AGENT:
            return self.actor.subject
        if self.subject_type == CallerType.AGENT:
            return self.subject
        return ""

    @property
    def user(self) -> str:
        """The subject's id when the subject is a person, otherwise ``""``."""
        return self.subject if self.subject_type == CallerType.USER else ""

    @property
    def external_actor(self) -> bool:
        """Whether the acting party was vouched for by another identity provider."""
        return self.actor is not None and self.actor.external

    @property
    def delegation(self) -> Delegation:
        """How the call was delegated. The least trustworthy condition wins: a malformed act,
        then a truncated chain, then a synthesised actor."""
        if self.actor is not None and self.actor.malformed:
            return Delegation.MALFORMED
        if self.chain_truncated:
            return Delegation.TRUNCATED
        if self.actor is not None and self.actor.synthesised:
            return Delegation.SYNTHESISED
        if self.delegated:
            return Delegation.DELEGATED
        return Delegation.DIRECT


@dataclass(slots=True)
class AuthContext:
    authenticated: bool = False
    authorized: bool = False
    auth_type: str = ""
    subject: str = ""
    issuer: str = ""
    audience: list[str] = field(default_factory=list)
    scopes: dict[str, bool] = field(default_factory=dict)
    credential_id: str = ""
    properties: dict[str, str] = field(default_factory=dict)
    previous: "AuthContext | None" = None
    typed_properties: dict[str, Any] = field(default_factory=dict)
    caller: CallerContext | None = None


_MAX_AUTH_LAYERS = 64


def caller_layer(ac: AuthContext | None) -> AuthContext | None:
    """The auth layer the caller came from: the newest authenticated layer that carries a caller,
    walking from the head through ``previous``; ``None`` if no layer does. A later layer without
    a caller (api-key-auth, a backend credential, a failed check) does not hide it. Mirrors Go
    ``policy.CallerLayer``.
    """
    node, hops = ac, 0
    while node is not None and hops < _MAX_AUTH_LAYERS:
        if node.authenticated and node.caller is not None:
            return node
        node, hops = node.previous, hops + 1
    return None


def resolve_caller(ac: AuthContext | None) -> tuple[CallerContext, bool]:
    """A copy of the caller on :func:`caller_layer`, and ``True``.

    When no layer carries a caller (the request was not authenticated, or only by api-key-auth,
    basic-auth or mtls-auth), returns an unknown caller and ``False``. Mirrors Go
    ``policy.ResolveCaller``.
    """
    node = caller_layer(ac)
    if node is None or node.caller is None:
        return CallerContext(), False
    return copy.deepcopy(node.caller), True


@dataclass(slots=True)
class SharedContext:
    """Data shared across a request's phases.

    ``resolved_operation`` is the canonical protocol operation this request
    resolved to, on an API kind whose operation cannot be read off the route.
    ``operation_path`` is not a substitute: a multiplexed transport puts every
    operation on one path — an A2A JSON-RPC endpoint serves all eleven
    operations at the same URL — so ``operation_path`` is identical for all of
    them, and the operation is only knowable after the request has been
    inspected.

    ``resolution_attributes`` are the protocol-derived facts the route's
    resolver captured in the same pass that identified that operation — an A2A
    message's ``contextId`` and ``taskId``, for instance. They exist so the
    request payload is parsed once, and they are the only way a body-sourced
    value can reach a *request-header-phase* policy, which is handed no body of
    its own. Names are namespaced by the producing protocol
    (``"a2a.context.id"``); the set is small and closed per protocol, and is not
    a projection of the payload.

    Values in ``resolution_attributes`` are attacker-controlled in the general
    case — they come out of a request body — and the gateway bounds them in
    count and length before sending them. Bounded protocol facts and unbounded
    caller-supplied identifiers sit side by side, so a policy using one as a
    metric label or a cache key has to know which it has.

    Unlike the Go SDK, which wraps these in a read-only ``ResolutionAttributes``
    type, this is a plain ``dict``. That wrapper exists because in Go a route
    resolved at deploy time shares one live map with every request on it, so a
    policy writing to it would leak one request's data into the next. The
    condition does not exist here: the context arrives over the executor's gRPC
    stream, so deserialization already hands every request its own dict, and
    nothing a policy does to it travels back — the gateway reads actions from a
    policy, never a mutated context.

    Both are empty for a route whose chain is fixed by the route itself, which
    is every API kind that shipped before Agent — so a policy reads the empty
    value as "not applicable", never as a failure to resolve.

    The two are appended after ``auth_context`` rather than placed beside
    ``operation_path`` where they belong by meaning. This is a published
    dataclass with no ``kw_only``, so its field order *is* its positional
    constructor: inserting ahead of ``auth_context`` would silently bind an
    existing caller's tenth positional argument to ``resolved_operation`` and
    leave ``auth_context`` as ``None``. Reading order is not worth a silent
    miswiring in code we cannot see. Field order is not what makes this a mirror
    of the Go package — the field set and their semantics are.
    """

    project_id: str = ""
    request_id: str = ""
    metadata: dict[str, Any] = field(default_factory=dict)
    api_id: str = ""
    api_name: str = ""
    api_version: str = ""
    api_kind: str = ""
    api_context: str = ""
    operation_path: str = ""
    auth_context: AuthContext | None = None
    resolved_operation: str = ""
    resolution_attributes: dict[str, str] = field(default_factory=dict)


@dataclass(slots=True)
class Body:
    content: bytes | None = None
    end_of_stream: bool = False
    present: bool = False


@dataclass(slots=True)
class StreamBody:
    chunk: bytes = b""
    end_of_stream: bool = False
    index: int = 0


@dataclass(slots=True)
class DownstreamRequest:
    """Snapshot of the request as received from the downstream client, captured
    before any policy mutation.

    ``headers`` is ``Headers | None`` (defaulting to ``None``) to mirror the Go
    SDK's nilable ``Headers *Headers``: the kernel leaves it ``None`` when no
    snapshot is available, rather than substituting an empty ``Headers()`` that
    a policy could not distinguish from "the client sent no headers".
    """

    headers: Headers | None = None
    path: str = ""
    method: str = ""
    authority: str = ""
    scheme: str = ""


@dataclass(slots=True)
class DownstreamContext:
    """Downstream client, carrying a snapshot of the client request.

    Access the snapshot via ``downstream.request.headers``, mirroring the
    upstream side's ``upstream.response.headers``. ``request`` is
    ``DownstreamRequest | None`` (defaulting to ``None``), left ``None`` by the
    kernel when no snapshot is available.
    """

    request: DownstreamRequest | None = None


@dataclass(slots=True)
class UpstreamRequestContext:
    """Route's resolved upstream target during the request phase.

    ``name`` replaces the internal Envoy cluster name. Use ``url`` to
    address the actual upstream (e.g. for request signing); the client-facing
    authority/scheme on the context must not be used for that.
    """

    name: str = ""
    url: str = ""
    base_path: str = ""


@dataclass(slots=True)
class UpstreamResponse:
    """Snapshot of the response as received from the upstream backend, captured
    before any policy mutation.

    ``headers`` is ``Headers | None`` (defaulting to ``None``), mirroring the Go
    SDK's nilable ``Headers *Headers``.
    """

    headers: Headers | None = None
    status_code: int = 0


@dataclass(slots=True)
class UpstreamResponseContext:
    """Route's resolved upstream target during the response phase, carrying a
    snapshot of the upstream response.
    """

    name: str = ""
    url: str = ""
    base_path: str = ""
    response: UpstreamResponse | None = None


@dataclass(slots=True)
class RequestHeaderContext:
    shared: SharedContext
    headers: Headers = field(default_factory=Headers)
    path: str = ""
    method: str = ""
    authority: str = ""
    scheme: str = ""
    vhost: str = ""
    downstream: DownstreamContext | None = None
    upstream: UpstreamRequestContext | None = None


@dataclass(slots=True)
class RequestContext:
    shared: SharedContext
    headers: Headers = field(default_factory=Headers)
    body: Body | None = None
    path: str = ""
    method: str = ""
    authority: str = ""
    scheme: str = ""
    vhost: str = ""
    downstream: DownstreamContext | None = None
    upstream: UpstreamRequestContext | None = None


@dataclass(slots=True)
class ResponseHeaderContext:
    shared: SharedContext
    request_headers: Headers = field(default_factory=Headers)
    request_body: Body | None = None
    request_path: str = ""
    request_method: str = ""
    response_headers: Headers = field(default_factory=Headers)
    response_status: int = 200
    downstream: DownstreamContext | None = None
    upstream: UpstreamResponseContext | None = None


@dataclass(slots=True)
class ResponseContext:
    shared: SharedContext
    request_headers: Headers = field(default_factory=Headers)
    request_body: Body | None = None
    request_path: str = ""
    request_method: str = ""
    response_headers: Headers = field(default_factory=Headers)
    response_body: Body | None = None
    response_status: int = 200
    downstream: DownstreamContext | None = None
    upstream: UpstreamResponseContext | None = None


@dataclass(slots=True)
class RequestStreamContext:
    shared: SharedContext
    headers: Headers = field(default_factory=Headers)
    path: str = ""
    method: str = ""
    authority: str = ""
    scheme: str = ""
    vhost: str = ""
    downstream: DownstreamContext | None = None
    upstream: UpstreamRequestContext | None = None


@dataclass(slots=True)
class ResponseStreamContext:
    shared: SharedContext
    request_headers: Headers = field(default_factory=Headers)
    request_body: Body | None = None
    request_path: str = ""
    request_method: str = ""
    response_headers: Headers = field(default_factory=Headers)
    response_status: int = 200
    downstream: DownstreamContext | None = None
    upstream: UpstreamResponseContext | None = None


@dataclass(slots=True)
class FaultContext:
    """What a fault policy receives through ``on_fault``.

    Declares its response fields directly rather than subclassing :class:`ResponseContext`.
    The inheritance made the two look interchangeable when they are not — a fault handler
    reads a response that has already failed and cannot forward it — and it meant a handler
    could be passed to a function annotated for the response phase and type-check cleanly.
    The field set is otherwise identical, so a handler reads the same values by the same
    names.

    The fields below the response set describe WHY the fault flow is running.

    ``source`` names which actor produced the failure, so a handler can tell a policy rejection
    from an upstream failure. There is deliberately no "trigger": which phase noticed a failure
    is an engine routing concern and nothing a handler should branch on.

    Note what ``source`` is NOT for. It says who produced the response, never what went wrong:
    read ``fault.type`` for the class of failure, ``fault.code`` for exactly what went wrong, an
    empty ``policy`` for "no policy caused this". Expect ``fault`` to be None precisely when
    ``source`` is ``backend`` — another service's 500 is not the gateway's to classify.
    """

    shared: SharedContext
    #: The originating request (read-only, from the request phase).
    request_headers: Headers = field(default_factory=Headers)
    request_body: Body | None = None
    request_path: str = ""
    request_method: str = ""
    #: The rest of the request identity. Carried on the two request-phase contexts and
    #: neither response-phase one, so the gateway supplies them from whichever phase context
    #: holds them — a handler reads the same three values whatever phase failed. Empty when
    #: the request never reached the phase that knows them.
    request_authority: str = ""
    request_scheme: str = ""
    request_vhost: str = ""
    #: The response the client is receiving. ``response_body`` is None when there is none.
    response_headers: Headers = field(default_factory=Headers)
    response_body: Body | None = None
    response_status: int = 200
    #: Snapshot of the client request headers, captured before any policy mutation.
    downstream: DownstreamContext | None = None
    #: The route's resolved upstream target, and the snapshot of the upstream response
    #: headers captured before any policy mutation. Populated for a REQUEST-phase failure
    #: too, where the request never reached the target: ``response`` stays None, because no
    #: upstream response existed. Reading ``name``/``url`` is what tells a handler which
    #: backend a rejected request was bound for.
    upstream: UpstreamResponseContext | None = None

    #: The status before a policy changed it, and 0 when nothing did. Not otherwise
    #: recoverable — once a guardrail turns a 200 into a 422 the upstream's own status is gone.
    original_status: int = 0
    #: The policy that caused the failure. EMPTY means no policy did (a router failure),
    #: never "unknown".
    policy: str = ""
    policy_version: str = ""
    #: The phase the failing policy was executing in — one of the ExecutionPhase values, as
    #: a plain string. Completes the attribution the two fields above start: which policy,
    #: which version, doing what.
    #:
    #: EMPTY exactly when ``policy`` is, and for the same reason. A router failure names no
    #: policy, so there is no policy phase to name; reporting whichever phase the engine
    #: happened to be in would answer "where did the gateway notice this?" — a different
    #: question, and deliberately not on offer. Also empty for a failure raised mid-stream,
    #: which attributes no policy.
    policy_phase: str = ""
    #: True when the status, headers and at least one body chunk have ALREADY reached the
    #: client, so nothing this handler returns can change what they see. True only for a
    #: failure raised mid-stream. Read it to do the part that still works — notify, record —
    #: and skip the part that cannot.
    response_committed: bool = False
    #: The matched route, for correlating a fault with deployed configuration.
    route_key: str = ""
    #: Which actor produced this error response — one of the :class:`FaultSource` values.
    #: Never empty on the fault path.
    #:
    #: The distinction no status can express: a backend answering 503 and the router failing
    #: to reach that backend are both 503, and they mean opposite things. One says the API is
    #: up and refusing, the other that the gateway never got there.
    source: str = ""
    #: What the producing policy — or, for a router failure, the gateway — said about the
    #: failure. ``None`` when nothing described it, which includes every BACKEND error.
    fault: FaultDetails | None = None


@dataclass(slots=True)
class PolicyMetadata:
    route_name: str = ""
    api_id: str = ""
    api_name: str = ""
    api_version: str = ""
    attached_to: str = ""


@dataclass(slots=True)
class ExecutionContext:
    request_id: str
    phase: ExecutionPhase
    deadline: datetime | None = None
    route_name: str = ""
    policy_name: str = ""
    policy_version: str = ""
    trace_id: str | None = None
    span_id: str | None = None
    _is_cancelled: Callable[[], bool] | None = None

    def is_cancelled(self) -> bool:
        """Return true when the current execution has been cancelled."""
        if self._is_cancelled is None:
            return False
        return self._is_cancelled()
