#!/usr/bin/perl
# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# One HTTP request to the Router (Envoy) admin interface over its unix socket.
#
# The admin interface listens on a unix socket rather than a TCP port, and bash's
# /dev/tcp cannot reach one, so the entrypoint and the health check call this
# instead. Prints the status code and exits non-zero when the socket cannot be
# reached, so callers can branch on either.
#
# perl rather than python: perl and IO::Socket::UNIX ship in the Envoy base image,
# so reaching the admin interface costs no package of its own and does not tie the
# health check or the shutdown drain to a python runtime being installed.
#
#     admin-request.pl <socket> <METHOD> <path> [timeout_seconds]

use strict;
use warnings;
use IO::Socket::UNIX ();
use POSIX ();

# Only the status line is wanted, so the read stops at the first CRLF. This cap
# bounds the buffer anyway, in case a peer streams a long first line and never
# sends one.
use constant MAX_STATUS_BYTES => 8192;

if (@ARGV < 3) {
    print STDERR "usage: admin-request.pl <socket> <METHOD> <path> [timeout]\n";
    exit 2;
}

my ($socket_path, $method, $request_path) = @ARGV[0 .. 2];

# The method and path are placed directly into the request line, so both are held
# to the shape that line allows: letters for the method, and a leading slash
# followed by printable non-space characters for the path. Every call site passes
# a fixed constant today, and this keeps a later one to the same shape.
if ($method !~ /\A[A-Za-z]{1,16}\z/) {
    print STDERR "invalid method\n";
    exit 2;
}
if ($request_path !~ m{\A/[\x21-\x7e]{0,2048}\z}) {
    print STDERR "invalid request path\n";
    exit 2;
}
if (!length $socket_path) {
    print STDERR "invalid socket path\n";
    exit 2;
}
$method = uc $method;

# alarm() takes whole seconds, and alarm(0) cancels rather than fires, so a
# fractional timeout rounds up instead of disabling the bound entirely.
my $timeout = @ARGV > 3 ? POSIX::ceil($ARGV[3]) : 3;
$timeout = 1 if !$timeout || $timeout < 1;

my $request = "$method $request_path HTTP/1.1\r\n"
    . "Host: localhost\r\n"
    . "Content-Length: 0\r\n"
    . "Connection: close\r\n\r\n";

my $response = '';
my $failure;

# One alarm bounds connect, write and read together: IO::Socket's own Timeout
# covers the connect only, so a peer that accepts and then stays silent would
# otherwise hold the caller open through its shutdown.
eval {
    local $SIG{ALRM} = sub { die "timed out after ${timeout}s\n" };
    alarm $timeout;

    my $connection = IO::Socket::UNIX->new(
        Type    => IO::Socket::UNIX::SOCK_STREAM(),
        Peer    => $socket_path,
        Timeout => $timeout,
    ) or die "$!\n";

    # syswrite can write short; loop until the whole request is out.
    my $written = 0;
    while ($written < length $request) {
        my $count = $connection->syswrite($request, length($request) - $written, $written);
        die "write failed: $!\n" if !defined $count;
        die "write failed: peer closed\n" if $count == 0;
        $written += $count;
    }

    # The body is read and discarded so the peer never sees a half-closed
    # connection, but only up to the first CRLF: the status line is all that is
    # parsed, and /config_dump responses are large.
    while ($response !~ /\r\n/ && length($response) < MAX_STATUS_BYTES) {
        my $chunk;
        my $count = $connection->sysread($chunk, 256);
        last if !defined $count || $count == 0;
        $response .= $chunk;
    }
    $connection->close();

    alarm 0;
    1;
} or do {
    $failure = $@ || "unknown error\n";
    alarm 0;
};

if (defined $failure) {
    chomp $failure;
    print STDERR "admin socket $socket_path unreachable: $failure\n";
    exit 1;
}

my ($status_line) = split /\r\n/, $response, 2;
$status_line = '' if !defined $status_line;
my @parts = split ' ', $status_line;

if (@parts < 2 || $parts[1] !~ /\A[0-9]{3}\z/) {
    print STDERR "unexpected response from admin socket\n";
    exit 1;
}

print "$parts[1]\n";
exit 0;
