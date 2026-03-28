const std = @import("std");

pub const ModuleDefinition = struct {
    name: []const u8,
    version: []const u8,
    description: []const u8,
    enabled_by_default: bool = false,
};

const builtins = [_]ModuleDefinition{
    .{ .name = "host_info", .version = "1.0.0", .description = "Basic host identity and platform info", .enabled_by_default = true },
    .{ .name = "system_health", .version = "1.0.0", .description = "CPU, memory, disk, and load snapshots", .enabled_by_default = true },
    .{ .name = "process_snapshot", .version = "1.0.0", .description = "Process and service snapshot", .enabled_by_default = false },
    .{ .name = "site_probe_runner", .version = "1.0.0", .description = "HTTP, TCP, Ping, and SSL probes", .enabled_by_default = false },
    .{ .name = "task_executor", .version = "1.0.0", .description = "Restricted command execution", .enabled_by_default = false },
    .{ .name = "terminal_bridge", .version = "1.0.0", .description = "PTY bridge stub", .enabled_by_default = false },
};

pub const ModuleRegistry = struct {
    modules: []const ModuleDefinition = &.{},

    pub fn init() ModuleRegistry {
        return .{};
    }

    pub fn registerBuiltins(self: *ModuleRegistry) !void {
        self.modules = builtins[0..];
    }

    pub fn has(self: ModuleRegistry, name: []const u8) bool {
        return self.find(name) != null;
    }

    pub fn find(self: ModuleRegistry, name: []const u8) ?ModuleDefinition {
        for (self.modules) |module| {
            if (std.mem.eql(u8, module.name, name)) return module;
        }
        return null;
    }

    pub fn iter(self: ModuleRegistry) []const ModuleDefinition {
        return self.modules;
    }
};

pub fn builtinModuleNames() []const ModuleDefinition {
    return builtins[0..];
}
