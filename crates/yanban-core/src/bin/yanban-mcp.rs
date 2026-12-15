//! Standalone original MCP filesystem server for interoperability and contract tests.
fn main(){let path=std::env::args().nth(1).unwrap_or_default();if yanban_core::mcp::serve_filesystem(std::path::Path::new(&path)).is_err(){std::process::exit(1);}}
