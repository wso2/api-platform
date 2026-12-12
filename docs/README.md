# WSO2 API Platform Documentation

AI-ready, GitOps-driven API platform for full lifecycle management across cloud, hybrid, and on-premises deployments.

## Overview

The WSO2 API Platform is a complete platform that helps organizations build AI-ready APIs with comprehensive lifecycle management capabilities. The platform supports deployment on the cloud, fully on-premises, or in hybrid mode.

### Core Principles

Full API lifecycle coverage — from design and deployment to governance, analytics, and monetization.

- **Developer-first**: Optimized UX for all users across cloud, hybrid, and on-premises
- **GitOps-ready**: Configuration as code with separation of spec and execution
- **Minimal footprint**: Independent components, no hard dependencies
- **AI-ready**: MCP-enabled servers for AI agent integration
- **Policy-first gateway**: Envoy-based, everything beyond proxying is a policy

## Architecture

![High-Level Architecture Diagram showing system components and data/control flows](images/Govern-your-APIs.webp)

## Components

### API Gateway
Envoy-based API gateway for securing and routing API traffic.

- Built on Envoy Proxy
- Policy-first architecture (auth, rate limiting, analytics)
- Runs on VMs, containers, Kubernetes
- Single-tenant mode
- Optimized for AI/agentic flows

### Management Portal *(coming soon)*
Central control plane for managing gateways, APIs, policies, and governance.

### API Portal & MCP Hub *(coming soon)*
API Portal for API discovery, subscription, and consumption.

### API Designer *(coming soon)*
Standalone design tool for REST, GraphQL, and AsyncAPI specifications.

## Documentation

- [AI Gateway Overview](gateway/README.md) — Key concepts and architecture of the AI Gateway for LLM, MCP, and A2A traffic
- [AI Gateway Quick Start Guide](gateway/quick-start-guide.md) — Download, run, and route a first LLM request through the AI Gateway
- [AI Gateway Agent Governance](gateway/agent-governance/index.md) — Expose, secure, and govern A2A agents through the AI Gateway
- [AI Gateway Agent Identity and Delegation](gateway/agent-identity/index.md) — Tell AI agents from users, apply policies by caller, and audit authorization decisions
- [CLI](cli/README.md) — Command-line tool for managing the API Platform Gateway Controller
- [REST APIs](rest-apis/) — REST API references for platform components
- [Policies and Guardrails](https://github.com/wso2/gateway-controllers/blob/main/docs/README.md) — Gateway policies and guardrails for API traffic control
- [Performance](performance/README.md) — Gateway performance benchmarks and results
