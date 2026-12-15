fn main() {
    if yanban_core::pairing::mcp::stdio().is_err() {
        std::process::exit(1)
    }
}
