const std = @import("std");

pub const Sample = struct {
    probes_run: u32 = 0,
    probes_succeeded: u32 = 0,
    probes_failed: u32 = 0,
};

pub fn collect() Sample {
    return .{};
}

pub const ProbeResult = struct {
    success: bool,
    latency_ms: u64,
    error_msg: ?[]const u8,
};

pub fn runProbe(allocator: std.mem.Allocator, probe_type: []const u8, target: []const u8) ProbeResult {
    var timer = std.time.Timer.start() catch return .{ .success = false, .latency_ms = 0, .error_msg = "timer_init_failed" };

    if (std.mem.eql(u8, probe_type, "http") or std.mem.eql(u8, probe_type, "https")) {
        return runHttpProbe(allocator, target, &timer);
    } else if (std.mem.eql(u8, probe_type, "tcp")) {
        return runTcpProbe(allocator, target, &timer);
    } else {
        return .{ .success = false, .latency_ms = 0, .error_msg = "unsupported_probe_type" };
    }
}

fn runHttpProbe(allocator: std.mem.Allocator, target: []const u8, timer: *std.time.Timer) ProbeResult {
    var client = std.http.Client{ .allocator = allocator };
    defer client.deinit();

    const result = client.fetch(.{
        .location = .{ .url = target },
        .method = .GET,
    }) catch |err| {
        return errorToResult(err, timer);
    };

    const status = result.status;
    const is_success = @intFromEnum(status) >= 200 and @intFromEnum(status) < 400;

    return .{
        .success = is_success,
        .latency_ms = timer.read() / std.time.ns_per_ms,
        .error_msg = if (is_success) null else "http_error_status",
    };
}

fn runTcpProbe(allocator: std.mem.Allocator, target: []const u8, timer: *std.time.Timer) ProbeResult {
    var iter = std.mem.splitScalar(u8, target, ':');
    const host = iter.next() orelse return .{ .success = false, .latency_ms = timer.read() / std.time.ns_per_ms, .error_msg = "missing_host" };
    const port_str = iter.next() orelse return .{ .success = false, .latency_ms = timer.read() / std.time.ns_per_ms, .error_msg = "missing_port" };

    const port = std.fmt.parseInt(u16, port_str, 10) catch return .{ .success = false, .latency_ms = timer.read() / std.time.ns_per_ms, .error_msg = "invalid_port" };

    const stream = std.net.tcpConnectToHost(allocator, host, port) catch |err| {
        return errorToResult(err, timer);
    };
    stream.close();

    return .{
        .success = true,
        .latency_ms = timer.read() / std.time.ns_per_ms,
        .error_msg = null,
    };
}

fn errorToResult(err: anyerror, timer: *std.time.Timer) ProbeResult {
    return .{
        .success = false,
        .latency_ms = timer.read() / std.time.ns_per_ms,
        .error_msg = @errorName(err),
    };
}
