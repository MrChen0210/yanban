//! Portable statistics and SVG charts. No formulas or spreadsheet macros execute.
use serde::{Serialize,Deserialize};
pub fn parse_csv(b:&[u8])->Result<Vec<Vec<String>>,String>{
 if b.len()>crate::documents::FILE_LIMIT{return Err("CSV超过16MiB".into());}
 let mut reader=csv::ReaderBuilder::new().has_headers(false).flexible(true).from_reader(b);let mut rows=vec![];let mut cells=0;
 for record in reader.records(){let r=record.map_err(|_|"CSV需UTF-8，双引号/换行格式无效")?;cells+=r.len();if cells>100000{return Err("CSV超过100000单元格".into());}rows.push(r.iter().map(|v|v.trim_start_matches('\u{feff}').to_owned()).collect());}Ok(rows)
}
#[derive(Debug,Serialize,Deserialize)]pub struct Stats{pub count:usize,pub missing:usize,pub invalid:usize,pub sum:f64,pub mean:Option<f64>,pub min:Option<f64>,pub max:Option<f64>,pub median:Option<f64>,pub sample_stddev:Option<f64>}
pub fn stats(rows:&[Vec<String>],column:usize,header:bool)->Stats{
 let mut nums=vec![];let(mut missing,mut invalid)=(0,0);for row in rows.iter().skip(usize::from(header)){match row.get(column).map(|v|v.trim()).filter(|v|!v.is_empty()){None=>missing+=1,Some(t)=>match t.parse::<f64>(){Ok(n)if n.is_finite()=>nums.push(n),_=>invalid+=1}}}
 nums.sort_by(f64::total_cmp);let count=nums.len();let sum=nums.iter().sum::<f64>();let mean=(count>0).then(||sum/count as f64);let median=(count>0).then(||if count%2==1{nums[count/2]}else{(nums[count/2-1]+nums[count/2])/2.0});let sd=(count>1).then(||(nums.iter().map(|v|(v-mean.unwrap()).powi(2)).sum::<f64>()/(count-1)as f64).sqrt());Stats{count,missing,invalid,sum,mean,min:nums.first().copied(),max:nums.last().copied(),median,sample_stddev:sd}
}
pub fn chart(rows:&[Vec<String>],x:usize,y:usize,kind:&str,header:bool)->Result<String,String>{
 if !["bar","line","scatter"].contains(&kind){return Err("图表类型须为bar/line/scatter".into());}
 let points=rows.iter().skip(usize::from(header)).filter_map(|r|Some((r.get(x)?.clone(),r.get(y)?.trim().parse::<f64>().ok()?))).filter(|(_,y)|y.is_finite()).take(101).collect::<Vec<_>>();if points.is_empty()||points.len()>100{return Err("图表需1–100个有效数值点".into());}
 if kind=="scatter"&&points.iter().any(|(x,_)|!x.parse::<f64>().is_ok_and(f64::is_finite)){return Err("散点图X列必须为数值".into());}
 let low=points.iter().map(|p|p.1).fold(0.0,f64::min);let high=points.iter().map(|p|p.1).fold(0.0,f64::max);let range=(high-low).max(1e-9);let yy=|v:f64|320.0-260.0*(v-low)/range;
 let numeric=points.iter().map(|p|p.0.parse::<f64>().unwrap_or(0.0)).collect::<Vec<_>>();let xmin=numeric.iter().copied().fold(f64::INFINITY,f64::min);let xmax=numeric.iter().copied().fold(f64::NEG_INFINITY,f64::max);let xx=|i:usize|if kind=="scatter"{60.0+600.0*(numeric[i]-xmin)/(xmax-xmin).max(1e-9)}else{60.0+600.0*(i as f64+0.5)/points.len()as f64};
 let mut svg=format!("<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"720\" height=\"400\" viewBox=\"0 0 720 400\" role=\"img\" aria-label=\"数据图表\"><rect width=\"720\" height=\"400\" fill=\"#eff6ff\"/><g font-family=\"sans-serif\" font-size=\"12\" fill=\"#243650\"><path d=\"M60 40V320H680\" fill=\"none\" stroke=\"#8da8ca\"/><text x=\"8\" y=\"60\">{high:.3}</text><text x=\"8\" y=\"320\">{low:.3}</text>");
 if kind=="line"{svg.push_str(&format!("<polyline fill=\"none\" stroke=\"#2875d5\" stroke-width=\"3\" points=\"{}\"/>",points.iter().enumerate().map(|(i,p)|format!("{:.2},{:.2}",xx(i),yy(p.1))).collect::<Vec<_>>().join(" ")));}
 for(i,(label,value))in points.iter().enumerate(){let cx=xx(i);let cy=yy(*value);if kind=="bar"{let width=480.0/points.len()as f64;svg.push_str(&format!("<rect x=\"{:.2}\" y=\"{:.2}\" width=\"{width:.2}\" height=\"{:.2}\" fill=\"#2875d5\"><title>{}: {value}</title></rect>",cx-width/2.0,cy.min(yy(0.0)),(yy(0.0)-cy).abs(),crate::documents::xml(label)));}else{svg.push_str(&format!("<circle cx=\"{cx:.2}\" cy=\"{cy:.2}\" r=\"4\" fill=\"#2875d5\"><title>{}: {value}</title></circle>",crate::documents::xml(label)));}if points.len()<=20{svg.push_str(&format!("<text x=\"{cx:.2}\" y=\"345\" text-anchor=\"middle\">{}</text>",crate::documents::xml(&label.chars().take(12).collect::<String>())));}}
 svg.push_str("</g></svg>");Ok(svg)
}
