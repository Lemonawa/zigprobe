const std = @import("std");

pub const AgentConfig = struct {
    host_ws_url: []u8,
    agent_id: []u8,
    token: []u8,
    heartbeat_interval: u32,
    enabled_modules: [][]u8,
    site_probe_concurrency: u32,
    task_exec_policy: []u8,
    terminal_enabled: bool,

    pub fn deinit(self: *AgentConfig, allocator: std.mem.Allocator) void {
        allocator.free(self.host_ws_url);
        allocator.free(self.agent_id);
        allocator.free(self.token);
        for (self.enabled_modules) |item| allocator.free(item);
        allocator.free(self.enabled_modules);
        allocator.free(self.task_exec_policy);
        self.* = undefined;
    }
};

const RawConfig = struct {
    host_ws_url: []const u8,
    agent_id: []const u8,
    token: []const u8,
    heartbeat_interval: u32,
    enabled_modules: []const []const u8 = &.{},
    site_probe_concurrency: u32 = 1,
    task_exec_policy: []const u8 = "disabled",
    terminal_enabled: bool = false,
};

pub fn loadFromJson(allocator: std.mem.Allocator, json_text: []const u8) !AgentConfig {
    var parsed = try std.json.parseFromSlice(RawConfig, allocator, json_text, .{
        .ignore_unknown_fields = true,
    });
    defer parsed.deinit();

    const raw = parsed.value;
    var enabled_modules = try allocator.alloc([]u8, raw.enabled_modules.len);
    errdefer {
        for (enabled_modules) |item| allocator.free(item);
        allocator.free(enabled_modules);
    }
    for (raw.enabled_modules, 0..) |module, index| {
        enabled_modules[index] = try allocator.dupe(u8, module);
    }

    return .{
        .host_ws_url = try allocator.dupe(u8, raw.host_ws_url),
        .agent_id = try allocator.dupe(u8, raw.agent_id),
        .token = try allocator.dupe(u8, raw.token),
        .heartbeat_interval = raw.heartbeat_interval,
        .enabled_modules = enabled_modules,
        .site_probe_concurrency = raw.site_probe_concurrency,
        .task_exec_policy = try allocator.dupe(u8, raw.task_exec_policy),
        .terminal_enabled = raw.terminal_enabled,
    };
}

pub fn loadFromFile(allocator: std.mem.Allocator, path: []const u8) !AgentConfig {
    const contents = try std.fs.cwd().readFileAlloc(allocator, path, std.math.maxInt(usize));
    defer allocator.free(contents);
    return loadFromJson(allocator, contents);
}
