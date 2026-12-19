-- Request transformation Lua filter for HTTP method, path, and host rewriting.
-- Reads target values from dynamic metadata and replaces the corresponding headers.
-- This filter runs AFTER routing, so path rewrites here do NOT trigger route re-evaluation.
--
-- The path is computed here and written to :path: the API context stripped, the target
-- upstream's base path prepended. When the context is unknown here (the policy engine sends it
-- only with an upstream directive), the policy's path is written as it is, and the route's own
-- path rewrite (the context stripped, the API's upstream base path prepended) maps it when the
-- router forwards the request. A path this script completed must not get that rewrite: it
-- applies whenever the path still begins with the API context. So a completed path also goes
-- to dynamic metadata (namespace api_platform.request_transformation, key upstream_path), and
-- the router's upstream filter writes it back to :path after the route's rewrite. A route whose
-- rewrite maps its whole path to one fixed upstream path (an MCP endpoint, a GraphQL API, an
-- agent card) is marked fixed_upstream_path in its metadata; a path computed here doesn't follow
-- that mapping, so the route's rewrite stays in charge there. A wildcard operation's route
-- (an operation path ending in /*) is marked wildcard_operation: its rewrite forwards the bare
-- API context as the base path itself, with no slash added, and a path computed here does the same.

local UPSTREAM_PATH_NAMESPACE = "api_platform.request_transformation"
local UPSTREAM_PATH_KEY = "upstream_path"
local FIXED_UPSTREAM_PATH_KEY = "fixed_upstream_path"
local WILDCARD_OPERATION_KEY = "wildcard_operation"

local allowed_methods = {
  GET = true,
  POST = true,
  PUT = true,
  DELETE = true,
  PATCH = true,
  HEAD = true,
  OPTIONS = true,
}

local function normalize_method(value)
  if type(value) ~= "string" then
    return nil
  end
  return string.upper(value)
end

local function resolve_target_method(metadata)
  if metadata == nil then
    return nil
  end

  -- metadata["method"] is the single channel the policy engine uses (from mods.Method).
  return metadata["method"]
end

local function resolve_target_host(metadata)
  if metadata == nil then
    return nil
  end

  -- metadata["host"] is the single channel the policy engine uses (from mods.Host).
  return metadata["host"]
end

local function resolve_target_path(metadata)
  if metadata == nil then
    return nil
  end

  -- metadata["path"] is the single channel the policy engine uses: the dynamic-endpoint
  -- handler and path-changing policies (e.g. request-rewrite) both set it via mods.Path.
  return metadata["path"]
end

-- Strip API context from path and prepend upstream base path
-- E.g., context="/weather/v1.0", upstream="/anything", path="/weather/v1.0/api/v2"
-- returns "/anything/api/v2", true; path="/weather/v1.0?q=1" returns "/anything/?q=1", true
-- On a wildcard operation's route (wildcard_operation), the bare context gets no slash, as the
-- route's own rewrite forwards it: path="/weather/v1.0" returns "/anything", true, and
-- path="/weather/v1.0?q=1" returns "/anything?q=1", true.
-- The second result says whether the context was stripped, so the path is complete: the route's
-- own rewrite must not apply to it.
local function compute_upstream_path(handle, target_path, api_context, upstream_base_path, wildcard_operation)
  if target_path == nil or target_path == "" then
    return nil
  end

  -- Default values
  api_context = api_context or ""
  upstream_base_path = upstream_base_path or ""

  handle:logInfo("compute_upstream_path: target_path=" .. tostring(target_path) .. 
    " api_context=" .. tostring(api_context) .. 
    " upstream_base_path=" .. tostring(upstream_base_path))

  -- Strip the context prefix from target_path
  local relative_path = target_path
  local stripped = false
  local bare_context = false
  if api_context ~= "" and api_context ~= "/" then
    -- Check if target_path starts with api_context
    local prefix = string.sub(target_path, 1, #api_context)
    handle:logInfo("compute_upstream_path: checking prefix=" .. tostring(prefix))
    if prefix == api_context then
      relative_path = string.sub(target_path, #api_context + 1)
      if wildcard_operation and (relative_path == "" or string.sub(relative_path, 1, 1) == "?") then
        -- The bare context on a wildcard operation's route: its rewrite forwards the base path
        -- itself, with nothing added before a query.
        bare_context = true
      elseif relative_path == "" then
        relative_path = "/"
      elseif string.sub(relative_path, 1, 1) == "?" then
        -- A root operation's request with a query string: the path keeps its slash.
        relative_path = "/" .. relative_path
      end
      stripped = true
      handle:logInfo("compute_upstream_path: stripped to relative_path=" .. tostring(relative_path))
    else
      handle:logInfo("compute_upstream_path: prefix mismatch, not stripping")
    end
  elseif api_context == "/" then
    -- A root context leaves nothing to strip, so the path is complete once the base path is on
    -- it. The route's rewrite for a root context matches every path and would add the API's own
    -- base path to it again.
    stripped = true
    handle:logInfo("compute_upstream_path: root api_context, nothing to strip")
  else
    handle:logInfo("compute_upstream_path: no api_context, not stripping")
  end

  -- Prepend upstream base path
  if upstream_base_path == "" or upstream_base_path == "/" then
    if bare_context then
      return "/" .. relative_path, stripped
    end
    return relative_path, stripped
  end
  if bare_context then
    return upstream_base_path .. relative_path, stripped
  end

  -- Handle trailing slash in upstream_base_path and leading slash in relative_path
  if string.sub(upstream_base_path, -1) == "/" and string.sub(relative_path, 1, 1) == "/" then
    return upstream_base_path .. string.sub(relative_path, 2), stripped
  elseif string.sub(upstream_base_path, -1) ~= "/" and string.sub(relative_path, 1, 1) ~= "/" then
    return upstream_base_path .. "/" .. relative_path, stripped
  else
    return upstream_base_path .. relative_path, stripped
  end
end

-- Whether the route maps its whole path to one fixed upstream path (route metadata under this
-- filter's name).
local function route_maps_a_fixed_path(handle)
  local route_metadata = handle:metadata()
  return route_metadata ~= nil and route_metadata:get(FIXED_UPSTREAM_PATH_KEY) == true
end

-- Whether the route serves a wildcard operation (route metadata under this filter's name).
local function route_is_a_wildcard_operation(handle)
  local route_metadata = handle:metadata()
  return route_metadata ~= nil and route_metadata:get(WILDCARD_OPERATION_KEY) == true
end

function envoy_on_request(handle)
  local stream_info = handle:streamInfo()
  if stream_info == nil then
    return
  end

  local dynamic_metadata = stream_info:dynamicMetadata()
  local extproc_metadata = nil
  if dynamic_metadata ~= nil then
    extproc_metadata = dynamic_metadata:get("api_platform.policy_engine.envoy.filters.http.ext_proc")
  end

  -- Handle path rewriting
  local target_path = resolve_target_path(extproc_metadata)
  if target_path ~= nil and type(target_path) == "string" and target_path ~= "" then
    -- Get route metadata for context stripping and upstream path prepending
    -- Note: handle:metadata() only works for envoy.filters.http.lua namespace
    -- For custom namespaces like wso2.route, we need to use filterMetadata from route
    local api_context = nil
    local upstream_base_path = nil

    -- Access route metadata via streamInfo's filterState or by reading from dynamic metadata
    -- Since Lua filter's handle:metadata() only returns envoy.filters.http.lua namespace,
    -- we store api_context in dynamic metadata from ext_proc
    if extproc_metadata ~= nil then
      local ctx_val = extproc_metadata["api_context"]
      if ctx_val ~= nil then
        api_context = tostring(ctx_val)
      end
      local up_val = extproc_metadata["upstream_base_path"]
      if up_val ~= nil then
        upstream_base_path = tostring(up_val)
      end
      -- If a target upstream was set by dynamic-endpoint policy, use its base path instead
      local target_base = extproc_metadata["target_upstream_base_path"]
      if target_base ~= nil then
        local target_base_str = tostring(target_base)
        if target_base_str ~= "" and target_base_str ~= "nil" then
          upstream_base_path = target_base_str
        end
      end
    end

    handle:logInfo("path_rewrite: target_path=" .. tostring(target_path) ..
      " api_context=" .. tostring(api_context) ..
      " upstream_base_path=" .. tostring(upstream_base_path))

    -- Compute the final upstream path
    local final_path, complete = compute_upstream_path(handle, target_path, api_context, upstream_base_path,
      route_is_a_wildcard_operation(handle))
    if final_path ~= nil then
      handle:logInfo("path_rewrite: final_path=" .. tostring(final_path) .. " complete=" .. tostring(complete))
      handle:headers():replace(":path", final_path)
      if complete and not route_maps_a_fixed_path(handle) then
        -- Written back to :path by the router's upstream filter, after the route's own path
        -- rewrite, which would otherwise apply to this completed path a second time.
        stream_info:dynamicMetadata():set(UPSTREAM_PATH_NAMESPACE, UPSTREAM_PATH_KEY, final_path)
      end
    end
  end

  -- Handle host/authority rewriting
  local target_host = resolve_target_host(extproc_metadata)
  if target_host ~= nil and type(target_host) == "string" and target_host ~= "" then
    handle:logInfo("host_rewrite: target_host=" .. tostring(target_host))
    -- Replace both :authority (HTTP/2) and Host (HTTP/1) for compatibility
    handle:headers():replace(":authority", target_host)
    handle:headers():replace("host", target_host)
  end

  -- Handle HTTP method rewriting
  local target_method = resolve_target_method(extproc_metadata)
  if target_method ~= nil then
    local normalized = normalize_method(target_method)
    if normalized == nil then
      handle:logWarn("request transformation: target_method is not a string")
      return
    end

    if not allowed_methods[normalized] then
      handle:logWarn("request transformation: invalid target_method: " .. tostring(target_method))
      return
    end

    handle:headers():replace(":method", normalized)
  end
end
