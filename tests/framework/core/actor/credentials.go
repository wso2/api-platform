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

package actor

// Credentials contains login credentials for an actor.
type Credentials struct {
	Username string
	Password string
}

// Administrator returns the suite administrator's credentials.
func Administrator() Credentials {
	return Credentials{Username: "admin", Password: "admin"}
}

// Consumer returns the suite consumer's credentials.
func Consumer() Credentials {
	return Credentials{Username: "consumer", Password: "consumer"}
}

// Developer returns the suite developer's credentials.
func Developer() Credentials {
	return Credentials{Username: "developer", Password: "developer"}
}

// SecondDeveloper returns a second subscriber, for checks that one developer cannot reach
// another's resources. The administrator can't stand in for that user: it manages every
// subscription in the organization.
func SecondDeveloper() Credentials {
	return Credentials{Username: "developer2", Password: "developer2"}
}

// Publisher returns the suite publisher's credentials.
func Publisher() Credentials {
	return Credentials{Username: "publisher", Password: "publisher"}
}

// Viewer returns the suite's read-only console user, who holds the ap_viewer role.
func Viewer() Credentials {
	return Credentials{Username: "viewer", Password: "viewer"}
}

// Narrow returns the deliberately read-only actor used to distinguish scope and role authorization.
func Narrow() Credentials {
	return Credentials{Username: "narrow", Password: "narrow"}
}

// APIWriter returns the actor that manages APIs but only reads agents, used to show that agent
// writes need agent scopes rather than API ones.
func APIWriter() Credentials {
	return Credentials{Username: "api-writer", Password: "api-writer"}
}
