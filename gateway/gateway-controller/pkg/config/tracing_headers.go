/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package config

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"unicode"
)

// Environment variables that carry OTLP export headers, as the OpenTelemetry SDKs read them.
const (
	EnvOTLPTracesHeaders = "OTEL_EXPORTER_OTLP_TRACES_HEADERS"
	EnvOTLPHeaders       = "OTEL_EXPORTER_OTLP_HEADERS"
)

// TracingHeader is one header sent with every span export.
type TracingHeader struct {
	Name  string
	Value string
}

// tracingHeadersFromEnv reads the OTLP export headers, traces variable first, parsed as the OpenTelemetry Go SDK does.
func tracingHeadersFromEnv() ([]TracingHeader, error) {
	raw := strings.TrimSpace(os.Getenv(EnvOTLPTracesHeaders))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(EnvOTLPHeaders))
	}
	if raw == "" {
		return nil, nil
	}
	return parseTracingHeaders(raw)
}

// parseTracingHeaders splits key=value pairs on commas, skipping bad entries and lower-casing names.
func parseTracingHeaders(raw string) ([]TracingHeader, error) {
	byName := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		name, value, found := strings.Cut(pair, "=")
		if !found {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if !isHeaderToken(name) {
			continue
		}
		value, err := url.PathUnescape(value)
		if err != nil {
			continue
		}
		value = strings.TrimSpace(value)
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("OTLP header %q: value contains CR or LF", name)
		}
		byName[name] = value
	}

	headers := make([]TracingHeader, 0, len(byName))
	for name, value := range byName {
		headers = append(headers, TracingHeader{Name: name, Value: value})
	}
	sort.Slice(headers, func(i, j int) bool { return headers[i].Name < headers[j].Name })
	return headers, nil
}

// isHeaderToken reports whether name is a non-empty HTTP token.
func isHeaderToken(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if c > unicode.MaxASCII || !(unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}
