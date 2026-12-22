// Minimal llama-server compatible fixture used by the local acceptance harness.
// It implements GET /health and POST /completion only; the production app talks
// to the real llama.cpp llama-server through the identical HTTP seam.
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::thread;

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let mut port = 0u16;
    let mut index = 0;
    while index < args.len() {
        if args[index] == "--port" && index + 1 < args.len() {
            port = args[index + 1].parse().unwrap_or(0);
            index += 2;
            continue;
        }
        index += 1;
    }
    if port == 0 { port = 39377; }
    let listener = TcpListener::bind(("127.0.0.1", port)).expect("bind fixture llama-server");
    for stream in listener.incoming() {
        if let Ok(stream) = stream {
            thread::spawn(move || { let _ = handle(stream); });
        }
    }
}

fn handle(mut stream: TcpStream) -> std::io::Result<()> {
    let mut buffer = [0u8; 8192];
    let mut read = 0usize;
    loop {
        let n = stream.read(&mut buffer[read..])?;
        if n == 0 { return Ok(()); }
        read += n;
        if buffer[..read].windows(4).any(|window| window == b"\r\n\r\n") { break; }
        if read == buffer.len() { break; }
    }
    let head = String::from_utf8_lossy(&buffer[..read]).to_string();
    let mut content_length = 0usize;
    for line in head.split("\r\n") {
        if let Some(value) = line.to_ascii_lowercase().strip_prefix("content-length:") {
            content_length = value.trim().parse().unwrap_or(0);
        }
    }
    let header_end = head.find("\r\n\r\n").map(|index| index + 4).unwrap_or(read);
    let mut body = buffer[header_end..read].to_vec();
    while body.len() < content_length {
        let mut more = [0u8; 4096];
        let n = stream.read(&mut more)?;
        if n == 0 { break; }
        body.extend_from_slice(&more[..n]);
    }
    let first = head.lines().next().unwrap_or("");
    if first.starts_with("GET /health") {
        return respond(&mut stream, 200, "{\"status\":\"ok\"}");
    }
    if first.starts_with("POST /completion") {
        return respond(&mut stream, 200, "{\"content\":\"把刚才的结论整理成要点清单\"}");
    }
    respond(&mut stream, 404, "{\"error\":\"not found\"}")
}

fn respond(stream: &mut TcpStream, status: u16, body: &str) -> std::io::Result<()> {
    let reason = if status == 200 { "OK" } else { "Not Found" };
    let response = format!(
        "HTTP/1.1 {} {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
        status,
        reason,
        body.as_bytes().len(),
        body
    );
    stream.write_all(response.as_bytes())?;
    stream.flush()
}
