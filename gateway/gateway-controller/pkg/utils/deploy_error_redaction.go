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

package utils

import "github.com/wso2/api-platform/common/redact"

// redactedError is an error whose text has the secrets rendering produced masked. errors.Is and errors.As still
// see the error it wraps, so callers classify it as before.
type redactedError struct {
	err  error
	text string
}

func (e *redactedError) Error() string { return e.text }
func (e *redactedError) Unwrap() error { return e.err }

// redactError masks every secret in secrets from err's text. A deploy error can quote a value from the rendered
// definition, such as a policy parameter or a provider's credential, and its text reaches the REST response and
// the deployment ack sent to the control plane.
func redactError(err error, secrets []string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	text := err.Error()
	masked := redact.Redact(text, secrets)
	if masked == text {
		return err
	}
	return &redactedError{err: err, text: masked}
}
