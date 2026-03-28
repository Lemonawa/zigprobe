const std = @import("std");
const host_info = @import("modules/host_info.zig");
const modules = @import("modules.zig");
const protocol = @import("protocol.zig");
const runtime_mod = @import("runtime.zig");
const task_executor = @import("modules/task_executor.zig");
const system_health = @import("modules/system_health.zig");
const transport = @import("transport.zig");

pub fn run(allocator: std.mem.Allocator, runtime: *runtime_mod.Runtime, host: host_info.Sample, health: system_health.Sample) !void {
    var client = try runtime.connect(allocator);
    defer client.close();

    var session = AgentConnection{
        .allocator = allocator,
        .runtime = runtime,
        .client = &client,
        .session_id = "sess-bootstrap",
        .seq = 0,
        .running = std.atomic.Value(bool).init(true),
        .send_mutex = .{},
    };

    try session.sendHello(host);
    try session.sendAuth();
    try session.sendCapabilities();
    try session.sendTelemetry(health);

    const reader = try std.Thread.spawn(.{}, readerLoop, .{&session});
    defer session.running.store(false, .release);
    defer reader.join();

    while (session.running.load(.acquire)) {
        const interval = if (runtime.config.heartbeat_interval == 0) 15 else runtime.config.heartbeat_interval;
        std.Thread.sleep(@as(u64, interval) * std.time.ns_per_s);
        if (!session.running.load(.acquire)) break;
        try session.sendHeartbeat();
    }
}

const AgentConnection = struct {
    allocator: std.mem.Allocator,
    runtime: *runtime_mod.Runtime,
    client: *transport.Client,
    session_id: []const u8,
    seq: u64,
    running: std.atomic.Value(bool),
    send_mutex: std.Thread.Mutex,
    terminal_session: ?@import("modules/terminal_bridge.zig").Session = null,

    fn sendHello(self: *AgentConnection, host: host_info.Sample) !void {
        try self.sendEnvelope("hello", HelloPayload{
            .hostname = host.hostname,
            .platform = host.platform,
            .arch = host.arch,
            .kernel = host.kernel,
            .agent_version = host.agent_version,
        });
    }

    fn sendAuth(self: *AgentConnection) !void {
        try self.sendEnvelope("auth", AuthPayload{ .token = self.runtime.config.token });
    }

    fn sendCapabilities(self: *AgentConnection) !void {
        const defs = self.runtime.registry.iter();
        var caps: [16]CapabilityPayload = undefined;
        if (defs.len > caps.len) return error.TooManyCapabilities;
        for (defs, 0..) |definition, index| {
            caps[index] = .{
                .name = definition.name,
                .version = definition.version,
                .enabled = definition.enabled_by_default,
            };
        }
        try self.sendEnvelope("capabilities", CapabilitiesPayload{ .modules = caps[0..defs.len] });
    }

    fn sendTelemetry(self: *AgentConnection, health: system_health.Sample) !void {
        try self.sendEnvelope("telemetry", TelemetryPayload{
            .module = "system_health",
            .data = .{
                .cpu_percent = health.cpu_percent,
                .mem_percent = health.mem_percent,
                .disk_percent = health.disk_percent,
                .load_average_1m = health.load_average_1m,
                .load_average_5m = health.load_average_5m,
                .load_average_15m = health.load_average_15m,
            },
        });
    }

    fn sendHeartbeat(self: *AgentConnection) !void {
        try self.sendEnvelope("heartbeat", HeartbeatPayload{});
    }

    fn sendTaskResult(self: *AgentConnection, task_id: []const u8, command: []const u8, result: *task_executor.TaskExecution) !void {
        defer result.deinit(self.allocator);
        try self.sendEnvelope("task_result", TaskResultPayload{
            .task_id = task_id,
            .command = command,
            .success = result.success,
            .exit_code = result.exit_code,
            .stdout = result.stdout,
            .stderr = result.stderr,
        });
    }

    fn sendTerminalData(self: *AgentConnection, session_id: []const u8, data: []const u8) !void {
        try self.sendEnvelope("terminal_data", TerminalDataPayload{
            .session_id = session_id,
            .data = data,
        });
    }

    fn sendTerminalClosed(self: *AgentConnection, session_id: []const u8, reason: []const u8) !void {
        try self.sendEnvelope("terminal_closed", TerminalClosedPayload{
            .session_id = session_id,
            .reason = reason,
        });
    }

    fn sendProbeResult(self: *AgentConnection, target_id: i64, success: bool, latency_ms: u64, error_msg: ?[]const u8) !void {
        try self.sendEnvelope("probe_result", ProbeResultPayload{
            .target_id = target_id,
            .success = success,
            .latency_ms = latency_ms,
            .@"error" = error_msg,
        });
    }

    fn sendEnvelope(self: *AgentConnection, kind: []const u8, payload: anytype) !void {
        self.send_mutex.lock();
        defer self.send_mutex.unlock();
        var buffer: [4096]u8 = undefined;
        var timestamp_buffer: [32]u8 = undefined;
        const timestamp = try std.fmt.bufPrint(&timestamp_buffer, "{d}", .{std.time.timestamp()});
        var writer = std.Io.Writer.fixed(&buffer);
        var stringify: std.json.Stringify = .{
            .writer = &writer,
            .options = .{ .whitespace = .minified },
        };

        try stringify.beginObject();
        try stringify.objectField("type");
        try stringify.write(kind);
        try stringify.objectField("version");
        try stringify.write("v1");
        try stringify.objectField("agent_id");
        try stringify.write(self.runtime.config.agent_id);
        try stringify.objectField("session_id");
        try stringify.write(self.session_id);
        try stringify.objectField("timestamp");
        try stringify.write(timestamp);
        try stringify.objectField("seq");
        try stringify.write(self.nextSeq());
        try stringify.objectField("payload");
        try stringify.write(payload);
        try stringify.endObject();
        const encoded = writer.buffered();
        try self.client.writeText(encoded);
    }

    fn nextSeq(self: *AgentConnection) u64 {
        self.seq += 1;
        return self.seq;
    }
};

fn readerLoop(session: *AgentConnection) void {
    while (session.running.load(.acquire)) {
        const message = session.client.readTextMessage(session.allocator) catch |err| {
            switch (err) {
                error.Closed, error.EndOfStream, error.BrokenPipe => {
                    session.running.store(false, .release);
                    return;
                },
                else => {
                    session.running.store(false, .release);
                    return;
                },
            }
        };
        defer session.allocator.free(message);

        if (handleServerEnvelope(session, message) catch false) {
            continue;
        }
    }
}

fn handleServerEnvelope(session: *AgentConnection, text: []const u8) !bool {
    var parsed = try protocol.decodeEnvelope(session.allocator, text);
    defer parsed.deinit();

    const envelope = parsed.value;
    if (std.mem.eql(u8, envelope.type, "auth_result")) {
        if (envelope.payload.object.get("ok")) |ok_value| {
            if (ok_value.bool == false) session.running.store(false, .release);
        }
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "task_assign")) {
        const task_id = stringOrDefault(envelope.payload.object.get("task_id"), stringOrDefault(envelope.payload.object.get("id"), "task-unknown"));
        const command = stringOrDefault(envelope.payload.object.get("command"), "echo task");
        var execution = session.runtime.task_executor.execute(session.allocator, command) catch |err| blk: {
            break :blk try fallbackTaskExecution(session.allocator, command, err);
        };
        try session.sendTaskResult(task_id, command, &execution);
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "terminal_open")) {
        const session_id = stringOrDefault(envelope.payload.object.get("session_id"), "term-unknown");
        if (session.terminal_session) |*existing| {
            existing.deinit(session.allocator);
            session.terminal_session = null;
        }
        session.terminal_session = try session.runtime.terminal_bridge.open(session.allocator, session_id);
        try session.sendTerminalData(session_id, "terminal bridge connected");
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "terminal_input")) {
        const session_id = stringOrDefault(envelope.payload.object.get("session_id"), "term-unknown");
        const data = stringOrDefault(envelope.payload.object.get("data"), "");
        if (session.terminal_session) |*term| {
            const echoed = try session.runtime.terminal_bridge.input(session.allocator, term, data);
            defer session.allocator.free(echoed);
            try session.sendTerminalData(session_id, echoed);
        } else {
            try session.sendTerminalData(session_id, "terminal session not open");
        }
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "terminal_resize")) {
        const session_id = stringOrDefault(envelope.payload.object.get("session_id"), "term-unknown");
        if (session.terminal_session) |*term| {
            const rows = intOrDefault(envelope.payload.object.get("rows"), 24);
            const cols = intOrDefault(envelope.payload.object.get("cols"), 80);
            try session.runtime.terminal_bridge.resize(term, @intCast(rows), @intCast(cols));
            try session.sendTerminalData(session_id, "terminal resized");
        }
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "terminal_close")) {
        const session_id = stringOrDefault(envelope.payload.object.get("session_id"), "term-unknown");
        const reason = stringOrDefault(envelope.payload.object.get("reason"), "closed_by_host");
        if (session.terminal_session) |*term| {
            term.deinit(session.allocator);
            session.terminal_session = null;
        }
        try session.sendTerminalClosed(session_id, reason);
        return true;
    }

    if (std.mem.eql(u8, envelope.type, "probe_assign")) {
        const target_id = intOrDefault(envelope.payload.object.get("target_id"), 0);
        const probe_type = stringOrDefault(envelope.payload.object.get("type"), "http");
        const target = stringOrDefault(envelope.payload.object.get("target"), "");

        // Copy strings to pass to thread safely
        var thread_arena = std.heap.ArenaAllocator.init(std.heap.page_allocator);
        errdefer thread_arena.deinit();

        const arena = thread_arena.allocator();
        const probe_type_dup = try arena.dupe(u8, probe_type);
        const target_dup = try arena.dupe(u8, target);

        const thread = try std.Thread.spawn(.{}, runProbeThread, .{ session, target_id, probe_type_dup, target_dup, thread_arena });
        thread.detach();
        return true;
    }

    return false;
}

fn runProbeThread(session: *AgentConnection, target_id: i64, probe_type: []const u8, target: []const u8, arena_allocator: std.heap.ArenaAllocator) void {
    var arena = arena_allocator;
    defer arena.deinit();

    const probe_runner = @import("modules/site_probe_runner.zig");
    const result = probe_runner.runProbe(arena.allocator(), probe_type, target);

    session.sendProbeResult(target_id, result.success, result.latency_ms, result.error_msg) catch |err| {
        std.debug.print("Failed to send probe result: {}\n", .{err});
    };
}

fn fallbackTaskExecution(allocator: std.mem.Allocator, command: []const u8, err: anyerror) !task_executor.TaskExecution {
    const message = switch (err) {
        error.Disabled => "task execution disabled",
        else => "task execution failed",
    };
    return .{
        .command = try allocator.dupe(u8, command),
        .success = false,
        .exit_code = 1,
        .stdout = try allocator.dupe(u8, ""),
        .stderr = try allocator.dupe(u8, message),
    };
}

fn stringOrDefault(value: ?std.json.Value, default_value: []const u8) []const u8 {
    if (value) |v| {
        switch (v) {
            .string => |s| return s,
            else => return default_value,
        }
    }
    return default_value;
}

fn intOrDefault(value: ?std.json.Value, default_value: i64) i64 {
    if (value) |v| {
        switch (v) {
            .integer => |i| return i,
            .float => |f| return @intFromFloat(f),
            else => return default_value,
        }
    }
    return default_value;
}

const HelloPayload = struct {
    hostname: []const u8,
    platform: []const u8,
    arch: []const u8,
    kernel: []const u8,
    agent_version: []const u8,
};

const AuthPayload = struct {
    token: []const u8,
};

const CapabilityPayload = struct {
    name: []const u8,
    version: []const u8,
    enabled: bool,
};

const CapabilitiesPayload = struct {
    modules: []const CapabilityPayload,
};

const TelemetryData = struct {
    cpu_percent: f64,
    mem_percent: f64,
    disk_percent: f64,
    load_average_1m: f64,
    load_average_5m: f64,
    load_average_15m: f64,
};

const TelemetryPayload = struct {
    module: []const u8,
    data: TelemetryData,
};

const HeartbeatPayload = struct {};

const TaskResultPayload = struct {
    task_id: []const u8,
    command: []const u8,
    success: bool,
    exit_code: i32,
    stdout: []const u8,
    stderr: []const u8,
};

const TerminalDataPayload = struct {
    session_id: []const u8,
    data: []const u8,
};

const TerminalClosedPayload = struct {
    session_id: []const u8,
    reason: []const u8,
};

const ProbeResultPayload = struct {
    target_id: i64,
    success: bool,
    latency_ms: u64,
    @"error": ?[]const u8,
};
