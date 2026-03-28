pub const Sample = struct {
    processes_seen: u32 = 0,
    services_seen: u32 = 0,
};

pub fn collect() Sample {
    return .{};
}
