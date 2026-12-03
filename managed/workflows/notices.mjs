// esbuild's actual input graph chooses which third-party copyright notices ship.
import fs from "node:fs";
import path from "node:path";
const [source,output]=process.argv.slice(2);
const inputs=["inputs.json","document-inputs.json","preview-inputs.json"].flatMap(file=>Object.keys(JSON.parse(fs.readFileSync(file,"utf8")).inputs));
const dirs=new Set();
for(const name of inputs){
  if(!name.startsWith("node_modules/"))continue;
  let dir=path.dirname(name);
  while(dir!=="."&&!fs.existsSync(path.join(dir,"package.json")))dir=path.dirname(dir);
  if(dir!==".")dirs.add(dir);
}
let notes="Skid workflow engine\nIncludes T3 Tools workflow, document extraction, and HTML preview sources from v0.1.13, commit bc0f04da94f64b5e487c598761a43b4cf06b2ac9.\n\n"+fs.readFileSync(path.join(source,"../src/skid_managed/LICENSE.t3"),"utf8");
for(const dir of [...dirs].sort()){
  const pkg=JSON.parse(fs.readFileSync(path.join(dir,"package.json"),"utf8"));
  const files=fs.readdirSync(dir).filter(f=>/^(licen[sc]e|copying|notice)([. -]|$)/i.test(f));
  if(pkg.name==="saxes" && pkg.version==="6.0.0") {
    // The published 6.0.0 tarball omits its tagged source license.
    notes+="\nsaxes 6.0.0\n"+fs.readFileSync(path.join(source,"../documents/LICENSE.saxes"),"utf8");
    continue;
  }
  if(!files.length)throw Error("No license file for "+pkg.name);
  notes+="\n"+pkg.name+" "+pkg.version+"\n";
  for(const file of files.sort())notes+="\n"+fs.readFileSync(path.join(dir,file),"utf8")+"\n";
}
fs.writeFileSync(path.join(output,"skid-workflow-NOTICES.txt"),notes);
