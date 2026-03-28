const std = @import("std");
const config = @import("config.zig");
const modules = @import("modules.zig");
const host_info = @import("modules/host_info.zig");
const system_health = @import("modules/system_health.zig");
const runtime_mod = @import("runtime.zig");
const session = @import("session.zig");

pub fn main() !void {
    var gpa = std.heap.GeneralPurposeAllocator(.{}){};
    defer _ = gpa.deinit();
    const allocator = gpa.allocator();

    const args = try std.process.argsAlloc(allocator);
    defer std.process.argsFree(allocator, args);

    const config_path = if (args.len > 1) args[1] else "agent.json";
    const cfg = try config.loadFromFile(allocator, config_path);

    var runtime = runtime_mod.Runtime.init(cfg);
    defer runtime.deinit(allocator);

    var reg = modules.ModuleRegistry.init();
    try reg.registerBuiltins();

    var host = try host_info.collect(allocator, runtime_mod.AgentVersion);
    defer host.deinit(allocator);

    var stdout = std.fs.File.stdout().deprecatedWriter();
    try stdout.print("ZigProbe agent {s} ready\n", .{runtime_mod.AgentVersion});
    try stdout.print("config: {s} -> {s}\n", .{ config_path, runtime.config.agent_id });
    try stdout.print("modules: {d}, enabled: {d}\n", .{ reg.iter().len, runtime.enabledModuleCount() });
    try stdout.print("host: {s} on {s}/{s}\n", .{ host.hostname, host.platform, host.arch });
    const health = system_health.collect();
    try stdout.print("health: cpu={d:.2} mem={d:.2} disk={d:.2} load={d:.2}/{d:.2}/{d:.2}\n", .{
        health.cpu_percent,
        health.mem_percent,
        health.disk_percent,
        health.load_average_1m,
        health.load_average_5m,
        health.load_average_15m,
    });

    try session.run(allocator, &runtime, host, health);
}
