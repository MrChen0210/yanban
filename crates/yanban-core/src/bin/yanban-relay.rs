//! No configuration files, credentials, request logs or storage.
use tokio::net::TcpListener;
#[tokio::main(flavor = "current_thread")]
async fn main() {
    let address = std::env::args()
        .nth(1)
        .unwrap_or_else(|| "127.0.0.1:3473".to_string());
    let Ok(listener) = TcpListener::bind(&address).await else {
        std::process::exit(1)
    };
    if yanban_core::pairing::relay::serve(listener).await.is_err() {
        std::process::exit(2)
    }
}
