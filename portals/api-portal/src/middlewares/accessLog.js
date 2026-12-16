/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
'use strict';

const logger = require('../config/logger');
const constants = require('../utils/constants');
const { accessErrorCodeOf } = require('../utils/accessErrorCode');

/**
 * Access log: one line per request, written when the response has been sent.
 *
 * The line says what was asked for and how it ended, and nothing a request carries:
 *   logType     always "access", so these lines can be told from the rest of the log
 *   method      the HTTP method
 *   route       the route pattern that served the request (/:orgName/applications/:appId),
 *               never the URL, so no identifier, query string or OAuth code reaches the log;
 *               null when no route matched (a 404, or a file served without a route)
 *   status      the response status
 *   durationMs  from the request reaching this middleware to the response being sent
 *   actorId     the identity provider's subject of the signed-in user or token, when there is one
 *   errorCode   why the request failed, when a handler named it (see utils/accessErrorCode.js)
 *   clientIp    the client address as Express derives it under the 'trust proxy' setting,
 *               only when logging.access_log.include_client_ip is true
 *
 * Request and response bodies, query strings, headers and session identifiers are never written.
 */

const DEFAULT_EXCLUDE_PATHS = ['/health', '/ready', '/metrics', '/favicon.ico'];

/**
 * Marks a router mounted on a path with parameters, so its requests are logged under the mount's
 * pattern. Express only keeps the matched URL of a mount (/registry/acme), not the pattern
 * (/registry/:orgHandle), and that URL holds the values the route pattern is meant to keep out.
 *
 * @param {string} pattern the full mount pattern, base path included
 */
function accessLogMount(pattern) {
    return (req, res, next) => {
        req.accessLogMount = { baseUrl: req.baseUrl, pattern };
        next();
    };
}

function joinRoute(prefix, path) {
    const joined = `${prefix || ''}${typeof path === 'string' ? path : String(path)}`.replace(/\/{2,}/g, '/');
    return joined.length > 1 && joined.endsWith('/') ? joined.slice(0, -1) : joined || '/';
}

/** The mount pattern of the router the request is in now. */
function currentMount(req) {
    const mount = req.accessLogMount;
    return mount && mount.baseUrl === req.baseUrl ? mount.pattern : req.baseUrl;
}

/**
 * Records the router's mount at the moment a route matches.
 *
 * A route handler's pattern is relative to the router it sits in. Express sets req.route when the
 * route matches, while req.baseUrl is that router's mount, but restores req.baseUrl when the
 * request leaves the router: a route that passes an error to next() has its response sent by the
 * app's error handler, after the mount is gone. So the mount is read when req.route is set.
 */
function recordRouteMounts(req) {
    let route;
    Object.defineProperty(req, 'route', {
        configurable: true,
        enumerable: true,
        get() {
            return route;
        },
        set(value) {
            route = value;
            req.accessLogRouteMount = value ? currentMount(req) : undefined;
        },
    });
}

/**
 * The route pattern that served the request, or null.
 *
 * A request the REST API's OpenAPI validator answered before any handler ran (a 400 for an
 * invalid body, for example) has no route, but the validator has matched its operation, and its
 * pattern is already complete.
 */
function routeOf(req) {
    if (req.route && req.route.path !== undefined) {
        const mount = req.accessLogRouteMount !== undefined ? req.accessLogRouteMount : currentMount(req);
        return joinRoute(mount, req.route.path);
    }
    if (req.openapi && typeof req.openapi.expressRoute === 'string') return joinRoute('', req.openapi.expressRoute);
    return null;
}

function actorOf(req) {
    const sub = (req.user && req.user[constants.USER_ID]) || (req.auth && req.auth.rawSub);
    return typeof sub === 'string' && sub ? sub : undefined;
}

/**
 * @param {object} [options]
 * @param {string[]} [options.excludePaths] path prefixes that are not logged (health checks, static files)
 * @param {boolean} [options.includeClientIp] write the client address on each line
 */
function accessLogMiddleware(options = {}) {
    const excludePaths = options.excludePaths || DEFAULT_EXCLUDE_PATHS;
    const includeClientIp = options.includeClientIp === true;

    return (req, res, next) => {
        if (excludePaths.some((path) => req.path.startsWith(path))) {
            return next();
        }
        const start = process.hrtime.bigint();
        recordRouteMounts(req);
        res.once('finish', () => {
            const route = routeOf(req);
            const line = {
                logType: 'access',
                method: req.method,
                route,
                status: res.statusCode,
                durationMs: Number((process.hrtime.bigint() - start) / 1000000n),
            };
            const actorId = actorOf(req);
            if (actorId) line.actorId = actorId;
            const errorCode = accessErrorCodeOf(res);
            if (errorCode) line.errorCode = errorCode;
            if (includeClientIp) line.clientIp = req.ip || (req.socket && req.socket.remoteAddress) || 'unknown';
            logger.access(`${req.method} ${route || '-'} ${res.statusCode} ${line.durationMs}ms`, line);
        });
        next();
    };
}

module.exports = { accessLogMiddleware, accessLogMount, routeOf };
