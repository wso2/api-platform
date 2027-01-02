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

package debugapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// commandName is the first argument that turns a gateway binary into the debug helper.
const commandName = "debug"

// IsCommand reports whether args, the process arguments without the program name, ask for the
// debug helper instead of the gateway process itself.
func IsCommand(args []string) bool { return len(args) > 0 && args[0] == commandName }

// Command is the debug helper built into a gateway binary. It calls the process that serves
// SocketPath and prints the answer.
type Command struct {
	// Program is the name of the binary, used in messages.
	Program    string
	SocketPath string
	// Stdout receives only the result, so that it can be redirected to a file. Everything else
	// goes to Stderr.
	Stdout, Stderr io.Writer
}

const usageText = `Usage: %[1]s debug <command>

Looks inside the running %[1]s over its debug socket, without restarting it. Run it in
the container of the gateway, for example with kubectl exec.

Commands:
  log-level get                        Show the log level, and when a change ends
  log-level set <level> [--for 15m]    Change the log level for a limited time, 1h at most
  log-level reset                      Go back to the configured log level now
  profile get <type> [--seconds 30]    Write a profile to standard output
                                       Types: heap, goroutine, cpu, block, mutex
  config dump [--show-values]          Write the loaded configuration to standard output

Examples:
  %[1]s debug log-level set debug --for 30m
  %[1]s debug profile get heap > heap.pprof
`

// usageError is a mistake in the command line.
type usageError string

func (e usageError) Error() string { return string(e) }

// Run runs the helper with the process arguments (starting with "debug") and returns the exit
// code: 0 when it worked, 1 when the call failed, 2 when the command line is wrong.
func (c Command) Run(args []string) int {
	err := c.run(args[1:])
	var usage usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprintf(c.Stdout, usageText, c.Program)
		return 0
	case errors.As(err, &usage):
		fmt.Fprintf(c.Stderr, "Error: %v\n\n", usage)
		fmt.Fprintf(c.Stderr, usageText, c.Program)
		return 2
	default:
		fmt.Fprintf(c.Stderr, "Error: %v\n", err)
		return 1
	}
}

func (c Command) run(args []string) error {
	flags := flag.NewFlagSet(commandName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	duration := flags.String("for", "", "")
	seconds := flags.Int("seconds", 0, "")
	showValues := flags.Bool("show-values", false, "")
	words, err := parseInterspersed(flags, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(err.Error())
	}
	if len(words) < 2 {
		return usageError("a command is missing")
	}
	command, operands := words[0]+" "+words[1], words[2:]
	allow := func(operandCount int, flagNames ...string) error {
		if len(operands) != operandCount {
			return usageError(fmt.Sprintf("%q takes %d argument(s), got %d", command, operandCount, len(operands)))
		}
		var wrong error
		flags.Visit(func(f *flag.Flag) {
			if !slices.Contains(flagNames, f.Name) {
				wrong = usageError(fmt.Sprintf("%q does not take --%s", command, f.Name))
			}
		})
		return wrong
	}

	switch command {
	case "log-level get":
		if err := allow(0); err != nil {
			return err
		}
		return c.logLevel(http.MethodGet, "/log-level", nil)
	case "log-level set":
		if err := allow(1, "for"); err != nil {
			return err
		}
		return c.logLevel(http.MethodPost, "/log-level/override",
			logLevelOverride{Level: strings.ToLower(operands[0]), Duration: *duration})
	case "log-level reset":
		if err := allow(0); err != nil {
			return err
		}
		return c.logLevel(http.MethodPost, "/log-level/reset", nil)
	case "profile get":
		if err := allow(1, "seconds"); err != nil {
			return err
		}
		return c.profile(operands[0], *seconds)
	case "config dump":
		if err := allow(0, "show-values"); err != nil {
			return err
		}
		return c.call(http.MethodGet, "/config-dump?showValues="+strconv.FormatBool(*showValues), nil, requestTimeout, c.Stdout)
	default:
		return usageError(fmt.Sprintf("unknown command %q", command))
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

func (c Command) logLevel(method, path string, body any) error {
	var answer bytes.Buffer
	if err := c.call(method, path, body, 10*time.Second, &answer); err != nil {
		return err
	}
	var status LogLevelStatus
	if err := json.Unmarshal(answer.Bytes(), &status); err != nil {
		return fmt.Errorf("read the answer: %w", err)
	}
	if status.ExpiresAt == nil {
		_, err := fmt.Fprintf(c.Stdout, "Log level: %s (as configured)\n", status.Level)
		return err
	}
	_, err := fmt.Fprintf(c.Stdout, "Log level: %s until %s (%s left), then %s\n", status.Level,
		status.ExpiresAt.UTC().Format("15:04:05 MST"), time.Until(*status.ExpiresAt).Round(time.Second), status.ConfiguredLevel)
	return err
}

func (c Command) profile(profileType string, seconds int) error {
	recorded, known := profileTypes[profileType]
	if !known {
		return usageError(fmt.Sprintf("there is no profile type %q: use %s", profileType, profileTypeList))
	}
	// Seen when kubectl exec is given -t. A terminal also changes line endings, which would
	// break the profile even if the far end of it is a file.
	if isTerminal(c.Stdout) {
		return usageError("a profile is binary: send it to a file with \"> file.pprof\", and run kubectl exec without -t")
	}
	path := "/profiles/" + profileType
	if recorded {
		if seconds == 0 {
			seconds = defaultRecordingSeconds
		}
		fmt.Fprintf(c.Stderr, "Recording a %s profile for %d seconds...\n", profileType, seconds)
	}
	if seconds != 0 {
		path += "?seconds=" + strconv.Itoa(seconds)
	}
	return c.call(http.MethodGet, path, nil, requestTimeout, c.Stdout)
}

// call makes one request over the socket and copies the answer to out.
func (c Command) call(method, path string, body any, timeout time.Duration, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	// The host is a placeholder: the transport below always dials the socket.
	request, err := http.NewRequestWithContext(ctx, method, "http://localhost"+BasePath+path, payload)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")

	client := http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", c.SocketPath)
		},
	}}
	response, err := client.Do(request)
	if err != nil {
		return c.explain(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return answerError(response)
	}
	if _, err := io.Copy(out, response.Body); err != nil {
		return fmt.Errorf("the answer is incomplete: %w", err)
	}
	return nil
}

// explain turns a failed call into what to check.
func (c Command) explain(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("the running %[1]s does not answer on %[2]s. Check that it is running in this container "+
			"and that debug_socket.enabled is not false in its configuration", c.Program, c.SocketPath)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("not allowed to open %s. Run this as the user the %s runs as", c.SocketPath, c.Program)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("the running %s did not answer in time", c.Program)
	}
	return err
}

// answerError is the error the API answered with.
func answerError(response *http.Response) error {
	var answer errorResponse
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil || answer.Message == "" {
		return fmt.Errorf("the debug API answered %s", response.Status)
	}
	message := answer.Message
	for _, field := range answer.Errors {
		message += fmt.Sprintf(" %s: %s.", field.Field, field.Message)
	}
	return errors.New(message)
}

// isTerminal reports whether w is a terminal. The null device is a character device too, but
// takes binary output.
func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}
