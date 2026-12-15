// Throwaway check for #332 (docs/plans/several-windows.md): on macOS, does a
// window without focus hear the mouse, and does its first click count?
// Run on the Mac: npx -y electron@30 <this folder>
const { app, BrowserWindow } = require("electron");

const page = (name) => `<!doctype html><title>${name}</title><style>
body{font:18px system-ui;margin:24px;background:#141413;color:#f5f2ea}b{color:#e8875c}</style>
<h2>${name}</h2><p>Keyboard: <b id=f></b></p>
<p>Mouse moves heard WITHOUT the keyboard: <b id=m>0</b></p>
<p>Clicks that arrived while WITHOUT the keyboard: <b id=c>0</b></p>
<script>let m=0,c=0,had=document.hasFocus();const t=(i,v)=>document.getElementById(i).textContent=v;
setInterval(()=>{had=document.hasFocus();t("f",had?"here":"not here")},150);
addEventListener("mousemove",()=>{if(!document.hasFocus())t("m",++m)});
addEventListener("mousedown",()=>{if(!had)t("c",++c)});</script>`;

app.whenReady().then(() => {
  [["A: first click normal", 80, false], ["B: first click should count", 640, true]].forEach(([name, x, accept]) => {
    const win = new BrowserWindow({ x, y: 120, width: 520, height: 320, acceptFirstMouse: accept });
    win.loadURL("data:text/html;charset=utf-8," + encodeURIComponent(page(name)));
  });
});
app.on("window-all-closed", () => app.quit());
