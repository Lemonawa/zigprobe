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

    fn sendHello(self: *AgentConnection, host: host_info.Sample) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        try self.sendEnvelope("hello", try helloPayload(arena.allocator(), host));
    }

    fn sendAuth(self: *AgentConnection) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        try self.sendEnvelope("auth", try authPayload(arena.allocator(), self.runtime.config.token));
    }

    fn sendCapabilities(self: *AgentConnection) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        try self.sendEnvelope("capabilities", try capabilitiesPayload(arena.allocator(), self.runtime.registry.iter()));
    }

    fn sendTelemetry(self: *AgentConnection, health: @TypeOf(@import("modules/system_health.zig").collect())) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        try self.sendEnvelope("telemetry", try telemetryPayload(arena.allocator(), health));
    }

    fn sendHeartbeat(self: *AgentConnection) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        try self.sendEnvelope("heartbeat", .{ .object = std.json.ObjectMap.init(arena.allocator()) });
    }

    fn sendTaskResult(self: *AgentConnection, task_id: []const u8, command: []const u8, result: *task_executor.TaskExecution) !void {
        var arena = std.heap.ArenaAllocator.init(self.allocator);
        defer arena.deinit();
        defer result.deinit(self.allocator);
        try self.sendEnvelope("task_result", try taskResultPayload(arena.allocator(), task_id, command, result.*));
    }

    fn sendEnvelope(self: *AgentConnection, kind: []const u8, payload: std.json.Value) !void {
        self.send_mutex.lock();
        defer self.send_mutex.unlock();
        var buffer: [4096]u8 = undefined;
        var timestamp_buffer: [32]u8 = undefined;
        const timestamp = try std.fmt.bufPrint(&timestamp_buffer, "{d}", .{std.time.timestamp()});
        const envelope = protocol.Envelope{
            .type = kind,
            .version = "v1",
            .agent_id = self.runtime.config.agent_id,
            .session_id = self.session_id,
            .timestamp = timestamp,
            .seq = self.nextSeq(),
            .payload = payload,
        };
        const encoded = try protocol.encodeEnvelope(&buffer, envelope);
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

    return false;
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

fn helloPayload(allocator: std.mem.Allocator, host: host_info.Sample) !std.json.Value {
    var object = std.json.ObjectMap.init(allocator);
    try object.put("hostname", .{ .string = host.hostname });
    try object.put("platform", .{ .string = host.platform });
    try object.put("arch", .{ .string = host.arch });
    try object.put("kernel", .{ .string = host.kernel });
    try object.put("agent_version", .{ .string = host.agent_version });
    return .{ .object = object };
}

fn authPayload(allocator: std.mem.Allocator, token: []const u8) !std.json.Value {
    var object = std.json.ObjectMap.init(allocator);
    try object.put("token", .{ .string = token });
    return .{ .object = object };
}

fn capabilitiesPayload(allocator: std.mem.Allocator, defs: []const modules.ModuleDefinition) !std.json.Value {
    var modules_array = std.array_list.Managed(std.json.Value).init(allocator);
    for (defs) |definition| {
        var object = std.json.ObjectMap.init(allocator);
        try object.put("name", .{ .string = definition.name });
        try object.put("version", .{ .string = definition.version });
        try object.put("enabled", .{ .bool = definition.enabled_by_default });
        try modules_array.append(.{ .object = object });
    }

    var payload = std.json.ObjectMap.init(allocator);
    try payload.put("modules", .{ .array = modules_array });
    return .{ .object = payload };
}

fn telemetryPayload(allocator: std.mem.Allocator, health: @TypeOf(@import("modules/system_health.zig").collect())) !std.json.Value {
    var data = std.json.ObjectMap.init(allocator);
    try data.put("cpu_percent", .{ .float = health.cpu_percent });
    try data.put("mem_percent", .{ .float = health.mem_percent });
    try data.put("disk_percent", .{ .float = health.disk_percent });
    try data.put("load_average_1m", .{ .float = health.load_average_1m });
    try data.put("load_average_5m", .{ .float = health.load_average_5m });
    try data.put("load_average_15m", .{ .float = health.load_average_15m });

    var payload = std.json.ObjectMap.init(allocator);
    try payload.put("module", .{ .string = "system_health" });
    try payload.put("data", .{ .object = data });
    return .{ .object = payload };
}

fn taskResultPayload(allocator: std.mem.Allocator, task_id: []const u8, command: []const u8, result: task_executor.TaskExecution) !std.json.Value {
    var payload = std.json.ObjectMap.init(allocator);
    try payload.put("task_id", .{ .string = task_id });
    try payload.put("command", .{ .string = command });
    try payload.put("success", .{ .bool = result.success });
    try payload.put("exit_code", .{ .integer = result.exit_code });
    try payload.put("stdout", .{ .string = result.stdout });
    try payload.put("stderr", .{ .string = result.stderr });
    return .{ .object = payload };
}
