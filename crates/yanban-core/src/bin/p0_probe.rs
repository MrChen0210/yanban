//! Local acceptance probe: exercises public core functions without UI or credentials.
#[tokio::main(flavor="current_thread")]
async fn main(){
 let out=std::env::args().nth(1).expect("output path");let mut result=serde_json::Map::new();
 result.insert("source".into(),match yanban_core::research::source("https://doc.rust-lang.org/book/ch01-00-getting-started.html").await{Ok(v)=>serde_json::json!({"passed":!v.paragraphs.is_empty(),"citation":v}),Err(e)=>serde_json::json!({"passed":false,"error":e})});
 for(kind,q)in [("web","Rust programming"),("literature","Attention is all you need")]{let v=match yanban_core::research::search(q,kind).await{Ok(v)=>serde_json::json!({"passed":!v.is_empty(),"records":v}),Err(e)=>serde_json::json!({"passed":false,"error":e})};result.insert(kind.into(),v);}
 std::fs::write(out,serde_json::to_vec_pretty(&result).unwrap()).unwrap();println!("P0 core network probe saved (actual results in JSON)");
}
