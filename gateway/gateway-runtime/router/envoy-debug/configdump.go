/*
 * Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maskedText = "***"

// readableFields are the text fields of Envoy's configuration that are printed: names, addresses,
// paths and settings. Every other text is masked, so a field that a later release starts to use
// stays hidden until it is added here. Left out on purpose are header values, bodies, certificates,
// inline code, log formats, and the "details" of a rejected configuration, which can quote all of it.
// A path is printed even though it can hold a token, because most routing problems are about it.
var readableFields = fieldSet(`
	@type additional_request_headers_to_log additional_response_headers_to_log address
	alpn_protocols api_context api_id api_kind api_name api_type api_version
	buffer_flush_interval build.type category cipher_suites client_status cluster cluster_header
	cluster_name codec_type connect_timeout discovery_type dns_lookup_family dns_refresh_rate
	domains ecdh_curves exact filename forward_client_cert_details host_rewrite_literal hostname
	http.route id idle_timeout initial_fetch_timeout interval key last_update_attempt last_updated
	lb_id lb_policy log_name max_connection_duration max_stream_duration message_timeout method
	name path path_with_escaped_slashes_action prefix prefix_match prefix_rewrite project_id
	protocol regex request_attributes request_body_mode request_header_mode
	request_headers_timeout request_headers_to_remove request_timeout request_trailer_mode
	resource_api_version response_attributes response_body_mode response_header_mode
	response_headers_to_remove response_trailer_mode revision.sha revision.status
	route_config_name route_name san_type server_header_transformation server_name service_name
	sni ssl.version stat_prefix stream_idle_timeout substitution suffix tag timeout
	tls_maximum_protocol_version tls_minimum_protocol_version traffic_direction
	transport_api_version type type_urls untyped user_agent_name version_info vhost
`)

// headerFields hold headers and query parameters, where the value to compare with or to send can be
// a credential. Only their names are printed.
var headerFields = fieldSet("header headers query_parameters request_headers_to_add response_headers_to_add")

// headerNameFields are the readable fields below headerFields.
var headerNameFields = fieldSet("@type key name")

func fieldSet(names string) map[string]bool {
	set := map[string]bool{}
	for _, name := range strings.Fields(names) {
		set[name] = true
	}
	return set
}

// dumpConfig prints the configuration Envoy has loaded.
func (c command) dumpConfig(showValues bool) error {
	if showValues {
		return c.get("/config_dump")
	}
	dump, err := c.admin.call(http.MethodGet, "/config_dump")
	if err != nil {
		return err
	}
	defer dump.Close()
	// Printed only when complete, so that a failure cannot leave half a document in a file.
	var masked bytes.Buffer
	if err := maskConfig(&masked, dump); err != nil {
		return fmt.Errorf("read Envoy's configuration: %w", err)
	}
	_, err = masked.WriteTo(c.stdout)
	return err
}

// maskConfig copies a JSON document with the text outside readableFields masked. It keeps the order
// of the fields, which decoding into a map would not, because Envoy prints names first.
func maskConfig(out *bytes.Buffer, in io.Reader) error {
	m := masker{in: json.NewDecoder(in), out: out}
	m.in.UseNumber()
	if _, err := m.copyValue("", readableFields, 0); err != nil {
		return err
	}
	out.WriteByte('\n')
	if _, err := m.in.Token(); !errors.Is(err, io.EOF) {
		return errors.New("there is more than one document")
	}
	return nil
}

type masker struct {
	in  *json.Decoder
	out *bytes.Buffer
}

// copyValue copies the value of a field and returns it when it is text. The items of a list belong
// to the field that holds the list.
func (m masker) copyValue(field string, readable map[string]bool, depth int) (string, error) {
	token, err := m.in.Token()
	if err != nil {
		return "", err
	}
	switch value := token.(type) {
	case json.Delim:
		return "", m.copyItems(value, field, readable, depth)
	case string:
		if value != "" && !readable[field] {
			m.print(maskedText)
		} else {
			m.print(value)
		}
		return value, nil
	default:
		m.print(value)
		return "", nil
	}
}

func (m masker) copyItems(open json.Delim, field string, readable map[string]bool, depth int) error {
	if headerFields[field] {
		readable = headerNameFields
	}
	m.out.WriteString(open.String())
	empty := true
	for ; m.in.More(); empty = false {
		if !empty {
			m.out.WriteByte(',')
		}
		m.newLine(depth + 1)
		if open == '[' {
			if _, err := m.copyValue(field, readable, depth+1); err != nil {
				return err
			}
			continue
		}
		key, err := m.in.Token()
		if err != nil {
			return err
		}
		m.print(key)
		m.out.WriteString(": ")
		text, err := m.copyValue(key.(string), readable, depth+1)
		if err != nil {
			return err
		}
		// ":method" and the other pseudo-headers describe the request line, not a credential.
		if key == "name" && strings.HasPrefix(text, ":") {
			readable = readableFields
		}
	}
	end, err := m.in.Token()
	if err != nil {
		return err
	}
	if !empty {
		m.newLine(depth)
	}
	m.out.WriteString(end.(json.Delim).String())
	return nil
}

func (m masker) newLine(depth int) {
	m.out.WriteByte('\n')
	m.out.WriteString(strings.Repeat(" ", depth))
}

// print writes a name, text, number, boolean or null, none of which can fail to encode.
func (m masker) print(value any) {
	encoded, _ := json.Marshal(value)
	m.out.Write(encoded)
}
