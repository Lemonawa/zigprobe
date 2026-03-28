const std = @import("std");
const task_executor = @import("task_executor.zig");

pub const TerminalBridge = struct {
    enabled: bool = false,

    pub fn init(enabled: bool) TerminalBridge {
        return .{ .enabled = enabled };
    }

    pub fn open(self: TerminalBridge, allocator: std.mem.Allocator, session_id: []const u8) !Session {
        if (!self.enabled) return error.Disabled;

        var child = try spawnShell(allocator);
        errdefer {
            _ = child.kill() catch {};
            _ = child.wait() catch {};
        }

        return .{
            .id = try allocator.dupe(u8, session_id),
            .rows = 24,
            .cols = 80,
            .child = child,
        };
    }

    pub fn resize(self: TerminalBridge, session: *Session, rows: u16, cols: u16) !void {
        _ = self;
        session.rows = rows;
        session.cols = cols;
    }

    pub fn input(self: TerminalBridge, allocator: std.mem.Allocator, session: *Session, data: []const u8) ![]u8 {
        _ = self;

        if (session.closed) {
            return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] terminal session closed", .{session.id});
        }

        const trimmed = std.mem.trim(u8, data, " \r\n\t");
        if (trimmed.len == 0) {
            return allocator.dupe(u8, "");
        }
        if (!task_executor.isAllowed(trimmed)) {
            return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] forbidden: {s}", .{ session.id, trimmed });
        }

        const seq = session.command_seq;
        session.command_seq += 1;

        const marker_prefix = try std.fmt.allocPrint(allocator, "__ZIGPROBE_DONE_{d}__:", .{seq});
        defer allocator.free(marker_prefix);

        const script = try std.fmt.allocPrint(allocator, "{s}\nprintf '{s}%d\\n' $?\n", .{ trimmed, marker_prefix });
        defer allocator.free(script);

        session.child.stdin.?.writeAll(script) catch |err| switch (err) {
            error.BrokenPipe, error.ConnectionResetByPeer => {
                session.closeShell();
                return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] terminal session closed", .{session.id});
            },
            else => return err,
        };

        return try collectCommandOutput(allocator, session, marker_prefix);
    }
};

pub const Session = struct {
    id: []u8,
    rows: u16,
    cols: u16,
    child: std.process.Child,
    command_seq: u64 = 0,
    closed: bool = false,

    pub fn deinit(self: *Session, allocator: std.mem.Allocator) void {
        self.closeShell();
        allocator.free(self.id);
        self.* = undefined;
    }

    fn closeShell(self: *Session) void {
        if (self.closed) return;
        self.closed = true;
        _ = self.child.kill() catch {};
        _ = self.child.wait() catch {};
    }
};

fn spawnShell(allocator: std.mem.Allocator) !std.process.Child {
    var child = std.process.Child.init(&.{ "sh", "-s" }, allocator);
    child.stdin_behavior = .Pipe;
    child.stdout_behavior = .Pipe;
    child.stderr_behavior = .Pipe;
    try child.spawn();
    return child;
}

fn collectCommandOutput(allocator: std.mem.Allocator, session: *Session, marker_prefix: []const u8) ![]u8 {
    var poller = std.io.poll(allocator, enum { stdout, stderr }, .{
        .stdout = session.child.stdout.?,
        .stderr = session.child.stderr.?,
    });
    defer poller.deinit();

    var stdout_buf = std.array_list.Managed(u8).init(allocator);
    defer stdout_buf.deinit();
    var stderr_buf = std.array_list.Managed(u8).init(allocator);
    defer stderr_buf.deinit();

    var shell_closed = false;
    while (true) {
        try drainBuffered(poller.reader(.stdout), &stdout_buf);
        try drainBuffered(poller.reader(.stderr), &stderr_buf);

        if (std.mem.indexOf(u8, stdout_buf.items, marker_prefix) != null) {
            break;
        }

        if (!(try poller.poll())) {
            shell_closed = true;
            break;
        }
    }

    if (shell_closed) {
        session.closeShell();
    }

    const marker_index = std.mem.indexOf(u8, stdout_buf.items, marker_prefix) orelse stdout_buf.items.len;
    const command_output = stdout_buf.items[0..marker_index];
    const exit_code = parseExitCode(stdout_buf.items, marker_index + marker_prefix.len);

    if (command_output.len > 0 or stderr_buf.items.len > 0) {
        return try combineOutput(allocator, command_output, stderr_buf.items);
    }

    if (shell_closed) {
        return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] terminal session closed", .{session.id});
    }

    if (exit_code) |code| {
        if (code != 0) {
            return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] command exited with code {d}", .{ session.id, code });
        }
    }

    return std.fmt.allocPrint(allocator, "[agent-terminal:{s}] command finished with no output", .{session.id});
}

fn drainBuffered(reader: *std.Io.Reader, list: *std.array_list.Managed(u8)) !void {
    const buffered = reader.buffered();
    if (buffered.len == 0) return;
    try list.appendSlice(buffered);
    reader.tossBuffered();
}

fn parseExitCode(output: []const u8, start: usize) ?u8 {
    if (start >= output.len) return null;
    const newline = std.mem.indexOfScalarPos(u8, output, start, '\n') orelse output.len;
    const digits = output[start..newline];
    return std.fmt.parseInt(u8, digits, 10) catch null;
}

fn combineOutput(allocator: std.mem.Allocator, stdout: []const u8, stderr: []const u8) ![]u8 {
    var out = std.array_list.Managed(u8).init(allocator);
    defer out.deinit();

    if (stdout.len > 0) {
        try out.appendSlice(stdout);
    }

    if (stderr.len > 0) {
        if (out.items.len > 0 and out.items[out.items.len - 1] != '\n') {
            try out.append('\n');
        }
        try out.appendSlice(stderr);
    }

    return try out.toOwnedSlice();
}
