//! Persist image data as an explicit versioned envelope in model-facing text.
use base64::{Engine,engine::general_purpose::STANDARD};use serde_json::{Value,json};
pub const PREFIX:&str="\n<yanban-image-v1>";const END:&str="</yanban-image-v1>";
pub fn image_data(name:&str,b:&[u8])->Result<String,String>{
 if b.len()>4*1024*1024{return Err("图片超过4MiB".into());}let mime=if b.starts_with(b"\x89PNG\r\n\x1a\n"){if b.len()<24{return Err("PNG不完整".into());}let w=u32::from_be_bytes(b[16..20].try_into().unwrap())as u64;let h=u32::from_be_bytes(b[20..24].try_into().unwrap())as u64;if w*h>40_000_000{return Err("图片超过4000万像素".into());}"image/png"}else if b.starts_with(b"\xff\xd8\xff"){"image/jpeg"}else if b.len()>12&&&b[..4]==b"RIFF"&&&b[8..12]==b"WEBP"{"image/webp"}else{return Err("图片仅支持PNG/JPEG/WebP（按真实文件头核验）".into());};if name.chars().any(char::is_control){return Err("图片名无效".into());}Ok(format!("{PREFIX}data:{mime};base64,{}{END}",STANDARD.encode(b)))
}
pub fn validate_envelopes(s:&str)->Result<(),String>{let _=content(s)?;Ok(())}
pub fn content(s:&str)->Result<Value,String>{
 if !s.contains(PREFIX){return Ok(s.into());}let mut parts=vec![];let mut rest=s;let mut count=0;
 while let Some(i)=rest.find(PREFIX){let text=&rest[..i];if !text.is_empty(){parts.push(json!({"type":"text","text":text}));}rest=&rest[i+PREFIX.len()..];let end=rest.find(END).ok_or("图片附件标记不完整")?;let uri=&rest[..end];let(_,encoded)=uri.split_once(";base64,").ok_or("图片附件编码错误")?;let bytes=STANDARD.decode(encoded).map_err(|_|"图片Base64无效")?;let checked=image_data("image",&bytes)?;if checked!=format!("{PREFIX}{uri}{END}"){return Err("图片媒体类型不匹配".into());}parts.push(json!({"type":"image_url","image_url":{"url":uri}}));count+=1;if count>3{return Err("最多3张图片".into());}rest=&rest[end+END.len()..];}
 if !rest.is_empty(){parts.push(json!({"type":"text","text":rest}));}Ok(parts.into())
}
