// esbuild's actual input graph chooses which third-party copyright notices ship.
import fs from "node:fs";
import path from "node:path";
const [source,output]=process.argv.slice(2);
const inputs=["inputs.json","document-inputs.json","office-controls-inputs.json","preview-inputs.json","agy-inputs.json"].flatMap(file=>Object.keys(JSON.parse(fs.readFileSync(file,"utf8")).inputs));
const dirs=new Set();
for(const name of inputs){
  if(!name.startsWith("node_modules/"))continue;
  let dir=path.dirname(name);
  while(dir!=="."){
    const manifest=path.join(dir,"package.json");
    if(fs.existsSync(manifest)&&JSON.parse(fs.readFileSync(manifest,"utf8")).name)break;
    dir=path.dirname(dir);
  }
  if(dir!==".")dirs.add(dir);
}
let notes="Skid workflow engine\nIncludes T3 Tools workflow, pull request checks and watch evaluation, document extraction and preview, HTML preview, and Antigravity ACP sources from v0.1.13, commit bc0f04da94f64b5e487c598761a43b4cf06b2ac9.\n\n"+fs.readFileSync(path.join(source,"../src/skid_managed/LICENSE.t3"),"utf8");
for(const dir of [...dirs].sort()){
  const pkg=JSON.parse(fs.readFileSync(path.join(dir,"package.json"),"utf8"));
  const files=fs.readdirSync(dir).filter(f=>/^(licen[sc]e|copying|notice)([. -]|$)/i.test(f));
  // These exact published tarballs declare their license but omit its file.
  const upstream = {
    "saxes@6.0.0": "saxes", "@nodable/entities@2.1.1": "nodable-entities", "xml-naming@0.1.0": "xml-naming",
  }[pkg.name+"@"+pkg.version];
  if (upstream) {
    notes+="\n"+pkg.name+" "+pkg.version+"\n"+fs.readFileSync(path.join(source,"../documents/LICENSE."+upstream),"utf8");
    continue;
  }
  if(pkg.name==="isarray" && pkg.version==="1.0.0") {
    const readme=fs.readFileSync(path.join(dir,"README.md"), "utf8");
    const license=readme.slice(readme.indexOf("## License")).trim();
    if(!license.includes("Permission is hereby granted") || !license.endsWith("SOFTWARE.")) throw Error("Incomplete isarray notice");
    notes+="\nisarray 1.0.0\n"+license+"\n";
    continue;
  }
  if(!files.length)throw Error("No license file for "+pkg.name);
  notes+="\n"+pkg.name+" "+pkg.version+"\n";
  for(const file of files.sort())notes+="\n"+fs.readFileSync(path.join(dir,file),"utf8")+"\n";
}
fs.writeFileSync(path.join(output,"skid-workflow-NOTICES.txt"),notes);
