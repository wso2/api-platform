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

// Command envoy-debug looks inside the running Envoy (the Router) without restarting it.
//
// It is run inside the gateway-runtime container, with kubectl exec or docker exec, and calls
// Envoy's admin interface over its unix socket. Nothing is opened on a port. It uses only the
// standard library and knows nothing about the policy engine, so it goes wherever Envoy goes.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const usageText = `Usage: envoy-debug <command>

Looks inside the running Envoy over its admin socket, without restarting it. Run it in
the gateway-runtime container, for example with kubectl exec.

Commands:
  get <path>                           Print an admin page as Envoy returns it
  log-level get                        Show the log level, and when a change ends
  log-level set <level> [--for 15m]    Log more about connections and backends for a limited
                                       time, 1h at most
            [--loggers a,b]            Change these loggers instead
            [--allow-sensitive]        Allow loggers that can print access tokens
  log-level reset                      Go back to the level Envoy started with now
  config dump [--show-values]          Print the loaded configuration. Header values, bodies,
                                       certificates and other values that can hold a credential
                                       are masked

Paths for get:
  /clusters        Backends, their health and connections
  /stats           Counters. Add ?filter=<regex> to choose some
  /listeners       Addresses Envoy listens on
  /certs           Certificates and when they expire
  /config_dump     The loaded configuration, with its values
  /server_info     Version, state and uptime
  /memory          Memory in use
  /heap_dump       Memory profile, in pprof format
  /peak_heap_dump  The same, from when Envoy used the most memory

Examples:
  /app/envoy-debug get "/stats?filter=downstream_rq_active"
  /app/envoy-debug get /heap_dump > envoy-heap.pprof
  /app/envoy-debug log-level set debug --for 30m
`

const (
	socketPathVariable = "ROUTER_ADMIN_SOCKET_PATH"
	defaultSocketPath  = "/var/run/api-platform/envoy-admin.sock"
)

// usageError is a mistake in the command line.
type usageError string

func (e usageError) Error() string { return string(e) }

func main() {
	socketPath := os.Getenv(socketPathVariable)
	if socketPath == "" {
		socketPath = defaultSocketPath
	}
	os.Exit(command{admin: newAdminClient(socketPath, envoyTimeout), stdout: os.Stdout, stderr: os.Stderr}.run(os.Args[1:]))
}

type command struct {
	admin *adminClient
	// stdout receives only the result, so that it can be redirected to a file.
	stdout, stderr io.Writer
}

// run returns the exit code: 0 when it worked, 1 when the call failed, 2 when the command line
// is wrong.
func (c command) run(args []string) int {
	err := c.dispatch(args)
	var usage usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(c.stdout, usageText)
		return 0
	case errors.As(err, &usage):
		fmt.Fprintf(c.stderr, "Error: %v\n\n%s", usage, usageText)
		return 2
	default:
		fmt.Fprintf(c.stderr, "Error: %v\n", err)
		return 1
	}
}

func (c command) dispatch(args []string) error {
	flags := flag.NewFlagSet("envoy-debug", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	change := levelChange{}
	flags.DurationVar(&change.duration, "for", defaultDuration, "")
	loggers := flags.String("loggers", strings.Join(plainLoggers, ","), "")
	flags.BoolVar(&change.allowSensitive, "allow-sensitive", false, "")
	showValues := flags.Bool("show-values", false, "")
	words, err := parseInterspersed(flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return err
	case err != nil:
		return usageError(err.Error())
	case len(words) == 0:
		return usageError("a command is missing")
	}

	name, operands := words[0], words[1:]
	if name != "get" && len(operands) > 0 {
		name, operands = name+" "+operands[0], operands[1:]
	}
	allow := func(operandCount int, flagNames ...string) error {
		if len(operands) != operandCount {
			return usageError(fmt.Sprintf("%q takes %d argument(s), got %d", name, operandCount, len(operands)))
		}
		var wrong error
		flags.Visit(func(f *flag.Flag) {
			if !slices.Contains(flagNames, f.Name) {
				wrong = usageError(fmt.Sprintf("%q does not take --%s", name, f.Name))
			}
		})
		return wrong
	}

	switch name {
	case "get":
		if err := allow(1); err != nil {
			return err
		}
		return c.get(operands[0])
	case "log-level get":
		if err := allow(0); err != nil {
			return err
		}
		return c.showLogLevel()
	case "log-level set", holdCommand:
		if err := allow(1, "for", "loggers", "allow-sensitive"); err != nil {
			return err
		}
		change.level, change.loggers = operands[0], strings.Split(*loggers, ",")
		if name == holdCommand {
			return c.holdLogLevel(change)
		}
		return c.setLogLevel(change)
	case "log-level reset":
		if err := allow(0); err != nil {
			return err
		}
		return c.resetLogLevel()
	case "config dump":
		if err := allow(0, "show-values"); err != nil {
			return err
		}
		return c.dumpConfig(*showValues)
	default:
		return usageError(fmt.Sprintf("unknown command %q", name))
	}
}

// parseInterspersed parses flags wherever they stand between the other arguments, which it
// returns. The flag package alone stops at the first argument that is not a flag.
func parseInterspersed(flags *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return words, nil
		}
		words = append(words, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

// clock formats the end of a change for people.
func clock(until time.Time) string {
	return fmt.Sprintf("%s (%s left)", until.UTC().Format("15:04:05 MST"), time.Until(until).Round(time.Second))
}
