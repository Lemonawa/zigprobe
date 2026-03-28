const std = @import("std");
const config = @import("config.zig");
const modules = @import("modules.zig");
const task_executor = @import("modules/task_executor.zig");
const terminal_bridge = @import("modules/terminal_bridge.zig");
const transport = @import("transport.zig");

pub const AgentVersion = "0.1.0";

pub const Runtime = struct {
    config: config.AgentConfig,
    registry: modules.ModuleRegistry,
    task_executor: task_executor.Executor,
    terminal_bridge: terminal_bridge.TerminalBridge,

    pub fn init(cfg: config.AgentConfig) Runtime {
        var registry = modules.ModuleRegistry.init();
        registry.registerBuiltins() catch {};
        return .{
            .config = cfg,
            .registry = registry,
            .task_executor = task_executor.Executor.init(parseTaskPolicy(cfg.task_exec_policy)),
            .terminal_bridge = terminal_bridge.TerminalBridge.init(cfg.terminal_enabled),
        };
    }

    pub fn deinit(self: *Runtime, allocator: std.mem.Allocator) void {
        self.config.deinit(allocator);
        self.* = undefined;
    }

    pub fn enabledModuleCount(self: Runtime) usize {
        return self.config.enabled_modules.len;
    }

    pub fn connect(self: Runtime, allocator: std.mem.Allocator) !transport.Client {
        return transport.Client.connect(allocator, self.config.host_ws_url);
    }
};

pub fn parseTaskPolicy(policy: []const u8) task_executor.TaskPolicy {
    if (std.mem.eql(u8, policy, "whitelist")) return .whitelist;
    if (std.mem.eql(u8, policy, "allowlist")) return .allowlist;
    return .disabled;
}
