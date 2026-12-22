//! Real device pairing test client. Speaks the same one-time-code + Noise
//! protocol as the desktop DeviceHost; used by the task 7 verification suite.
use std::collections::HashMap;

fn arg_map(args: &[String]) -> HashMap<String, String> {
    let mut map = HashMap::new();
    let mut index = 0;
    while index < args.len() {
        if args[index].starts_with("--") {
            let key = args[index].trim_start_matches("--").to_string();
            if index + 1 < args.len() {
                map.insert(key, args[index + 1].clone());
                index += 2;
                continue;
            }
        }
        index += 1;
    }
    map
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let args = std::env::args().skip(1).collect::<Vec<_>>();
    let command = args.first().cloned().unwrap_or_default();
    let options = arg_map(&args);
    let port = options.get("port").and_then(|value| value.parse::<u16>().ok()).unwrap_or(3475);
    let relay = options.get("relay").cloned();
    let result = match command.as_str() {
        "pair" => {
            let code = options.get("code").cloned().unwrap_or_default();
            let name = options.get("name").cloned().unwrap_or_else(|| "测试设备".into());
            let kind = options.get("kind").cloned().unwrap_or_else(|| "phone".into());
            let platform = options.get("platform").cloned().unwrap_or_default();
            match relay.as_deref() {
                Some(address) => yanban_core::pairing::device::pair_relay(address, &code, &name, &kind, &platform).await,
                None => yanban_core::pairing::device::pair_local(port, &code, &name, &kind, &platform).await,
            }
        }
        "call" => {
            let key = options.get("key").cloned().unwrap_or_default();
            let method = options.get("method").cloned().unwrap_or_else(|| "device_status".into());
            let arguments = options
                .get("args")
                .and_then(|value| serde_json::from_str(value).ok())
                .unwrap_or_else(|| serde_json::json!({}));
            match relay.as_deref() {
                Some(address) => yanban_core::pairing::device::call_relay(address, &key, &method, arguments).await,
                None => yanban_core::pairing::device::call_local(port, &key, &method, arguments).await,
            }
        }
        _ => Err("用法：yanban-device pair (--port <端口> | --relay <中继>) --code <配对码> --name <名称> --kind <类型> --platform <平台> | call (--port <端口> | --relay <中继>) --key <长期凭据> --method <方法> [--args JSON]".into()),
    };
    match result {
        Ok(value) => {
            println!("{}", serde_json::to_string(&value).unwrap_or_default());
        }
        Err(error) => {
            eprintln!("{}", serde_json::json!({"error": error}));
            std::process::exit(1);
        }
    }
}
