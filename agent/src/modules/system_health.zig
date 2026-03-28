const std = @import("std");

pub const Sample = struct {
    cpu_percent: f64,
    mem_percent: f64,
    disk_percent: f64,
    load_average_1m: f64,
    load_average_5m: f64,
    load_average_15m: f64,
    collected_at: i64,
};

pub fn collect() Sample {
    return .{
        .cpu_percent = 0,
        .mem_percent = 0,
        .disk_percent = 0,
        .load_average_1m = 0,
        .load_average_5m = 0,
        .load_average_15m = 0,
        .collected_at = std.time.timestamp(),
    };
}
