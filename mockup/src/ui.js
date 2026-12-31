/* Motion engine and parts. One spring drives position, rotation and number, so they never disagree. */
const still=matchMedia('(prefers-reduced-motion:reduce)');
const clamp=(n,a,b)=>Math.min(b,Math.max(a,n));
const buzz=n=>{try{navigator.vibrate&&navigator.vibrate(n)}catch{}};
/* k = stiffness, z = damping ratio. z 1 = no overshoot (gauges must not lie). z < 1 = controls that click into place. */
function spring({from,to,v=0,k=170,z=1,on,done}){
 if(still.matches||document.hidden){on(to);done&&done();return()=>{}}
 let x=from,last=performance.now(),id,c=2*z*Math.sqrt(k);
 on(x);const step=t=>{let dt=Math.min(.05,(t-last)/1000);last=t;
  while(dt>0){const h=Math.min(dt,1/240);v+=(-k*(x-to)-c*v)*h;x+=v*h;dt-=h}
  if(Math.abs(x-to)<.12&&Math.abs(v)<2){on(to);done&&done();return}
  on(x);id=requestAnimationFrame(step)};
 id=requestAnimationFrame(step);return()=>cancelAnimationFrame(id)}
const wait=ms=>new Promise(r=>setTimeout(r,still.matches?Math.min(ms,120):ms));
/* the same spring as a CSS curve, for trays, keys and small moves */
(()=>{const n=36,pts=[];for(let i=0;i<=n;i++){const t=i/n*1.15,w=9.2,z=.86,wd=w*Math.sqrt(1-z*z);pts.push((1-Math.exp(-z*w*t)*(Math.cos(wd*t)+z*w/wd*Math.sin(wd*t))).toFixed(4))}pts[n]='1';
 if(CSS.supports('transition-timing-function','linear(0,1)'))document.documentElement.style.setProperty('--spring',`linear(${pts.join(',')})`)})();

const chev=c=>`<svg class="${c||''}" viewBox="0 0 7 12" aria-hidden="true"><path d="m1 1 5 5-5 5"/></svg>`;
const led=(s='',x='')=>`<i class="led ${s}" ${x}></i>`;
const defs=()=>`<svg width="0" height="0" style="position:absolute" aria-hidden="true"><defs>
 <linearGradient id="klit" x1=".18" y1=".08" x2=".8" y2=".95"><stop offset="0" stop-color="#fff" stop-opacity=".5"/><stop offset=".36" stop-color="#fff" stop-opacity=".04"/><stop offset=".62" stop-color="#000" stop-opacity=".1"/><stop offset="1" stop-color="#000" stop-opacity=".62"/></linearGradient>
 <linearGradient id="kface" x1=".2" y1="0" x2=".75" y2="1"><stop offset="0" stop-color="#3c4043"/><stop offset=".55" stop-color="#232628"/><stop offset="1" stop-color="#191b1d"/></linearGradient>
 <radialGradient id="kspec" cx=".34" cy=".2" r=".5"><stop offset="0" stop-color="#fff" stop-opacity=".26"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></radialGradient></defs></svg>`;

/* Thumbscrew. The knurl and the cross turn. The light and the shadow stay where the lamp is. */
function knob(teeth=26,icon=''){let d='';for(let i=0;i<teeth;i++){const a=i/teeth*Math.PI*2,c=Math.cos(a),s=Math.sin(a);d+=`M${(50+41*c).toFixed(2)} ${(50+41*s).toFixed(2)}L${(50+47.5*c).toFixed(2)} ${(50+47.5*s).toFixed(2)}`}
 return `<span class="knob"><svg class="turn" viewBox="0 0 100 100" aria-hidden="true"><circle class="k-rim" cx="50" cy="50" r="50"/><path class="k-teeth" d="${d}"/><circle class="k-face" cx="50" cy="50" r="37.500"/><path class="k-cross2" d="M50 37.500v28M37.500 51.500h28"/><path class="k-cross" d="M50 37v26M37 50h26"/></svg><svg viewBox="0 0 100 100" aria-hidden="true"><circle class="k-lit" cx="50" cy="50" r="45.500"/><circle class="k-ring" cx="50" cy="50" r="37.500"/><circle class="k-spec" cx="50" cy="50" r="37"/></svg>${icon?`<svg class="ico" viewBox="0 0 22 22" aria-hidden="true">${icon}</svg>`:''}</span>`}
/* put a knob at x,y. It rolls: angle = distance / radius. */
function place(el,x,y=0,extra=0){const r=el.offsetWidth/2||13;el.style.transform=`translate(${x}px,${y}px)`;const dist=Math.abs(y)>Math.abs(x)?y:x;el.querySelector('.turn').style.transform=`rotate(${(dist/r+extra).toFixed(3)}rad)`;el._x=x;el._y=y;el._e=extra}

/* Gauge: a slot with a fixed screw at zero and a screw that travels. */
const MAX=12;
const gauge=nums=>`<span class="gauge"><span class="slot"><span class="rail"></span>${knob()}${knob()}</span><span class="ticks">${Array.from({length:MAX+1},(_,i)=>`<i class="${i%3?'':'m'}" style="left:calc(13px + (100% - 27px)*${i/MAX})"></i>`).join('')}</span>${nums?`<span class="nums">${[0,3,6,9,12].map(n=>`<b style="left:calc(13px + (100% - 27px)*${n/MAX})">${n==12?'12 TB':n}</b>`).join('')}</span>`:''}</span>`;
class Gauge{
 constructor(el,on){this.el=el;this.on=on;this.slot=el.querySelector('.slot');this.rail=el.querySelector('.rail');[this.a,this.b]=el.querySelectorAll('.knob');this.v=null;this.park=true;this.x=null;this.turn=0;new ResizeObserver(()=>this.fix()).observe(this.slot)}
 px(v){return v==null?28:Math.max(28,(this.slot.offsetWidth-27)*v/MAX)}
 draw(x){this.x=x;place(this.b,x,0,this.turn);place(this.a,0,0,-this.turn);this.rail.style.width=Math.max(0,x)+'px';this.on&&this.on(Math.max(0,(x-28)/((this.px(this.v??1)-28)||1)),this)}
 fix(){if(!this.slot.offsetWidth||this.busy)return;this.draw(this.px(this.v))}
 /* unscrew first, then travel */
 async to(v,{turns=0,k=46}={}){this.v=v;this.stop&&this.stop();this.busy=true;this.el.classList.toggle('dead',v==null);
  if(!this.slot.offsetWidth){this.busy=false;return}
  if(this.x==null)this.x=this.px(null);
  if(turns)await new Promise(r=>{const t0=this.turn;this.stop=spring({from:0,to:100,k:70,on:n=>{this.turn=t0-n/100*turns*Math.PI*2;this.draw(this.x)},done:r})});
  await new Promise(r=>{this.stop=spring({from:this.x,to:this.px(v),k,on:n=>this.draw(n),done:r})});this.busy=false;this.fix()}
}

/* The disks: one metal plate, one gauge for each disk. The same on every server. */
class Disks{
 constructor({plain,n=2}={}){const e=this.el=document.createElement('div');e.className='srv';this.plain=plain;if(plain)e.setAttribute('aria-hidden','true');this.build(n)}
 build(n){this.n=n;const e=this.el,plain=this.plain,tag=plain?'div':'button',ds=DISKS[n];
  const bay=(n,i,x)=>`<${tag} class="bay" ${plain?'':`data-a="disk" data-i="${i}"`}><span class="bl"><span>${n}</span><span class="bv"><span class="bt"></span>${led()}</span></span>${gauge(x)}</${tag}>`;
  e.innerHTML=`<div class="plate ${n>2?'many':''}">${ds.map((d,i)=>bay(d.n,i,i==n-1)).join('')}</div>`;
  this.bays=[...e.querySelectorAll('.bay')].map(b=>({b,t:b.querySelector('.bt'),l:b.querySelector('.led'),g:new Gauge(b.querySelector('.gauge'),n=>this.onmove&&this.onmove(n,b))}))}
 bay(i,{t,l,v},o){const y=this.bays[i];if(t!=null)y.t.textContent=t;if(l!=null)y.l.className='led '+l;return v===undefined?null:y.g.to(v,o)}
}

/* Tray */
function openTray(host,html,label){closeTray(host,true);const back=host._by||document.activeElement,shell=host.querySelector('.shell');
 const veil=document.createElement('div');veil.className='veil';const t=document.createElement('section');t.className='tray';t.setAttribute('role','dialog');t.setAttribute('aria-modal','true');t.setAttribute('aria-label',label);t.tabIndex=-1;
 t.innerHTML=`<div class="grab"><span class="slot"></span></div><div class="body">${html}</div>`;host.append(veil,t);if(shell)shell.inert=true;void t.offsetHeight;veil.classList.add('in');t.classList.add('in');t.focus({preventScroll:true});host._tray={t,veil,back,shell};
 veil.onclick=()=>closeTray(host);const g=t.firstChild;let y0=null,dy=0,t0;
 g.onpointerdown=e=>{y0=e.clientY;t0=e.timeStamp;dy=0;g.setPointerCapture(e.pointerId);t.classList.add('drag')};
 g.onpointermove=e=>{if(y0==null)return;dy=e.clientY-y0;t.style.transform=`translateY(${dy<0?dy/9:dy}px)`;veil.style.opacity=clamp(1-dy/t.offsetHeight,0,1)};
 g.onpointerup=g.onpointercancel=e=>{if(y0==null)return;y0=null;t.classList.remove('drag');t.style.transform='';veil.style.opacity='';if(dy>110||dy/(e.timeStamp-t0)>.6)closeTray(host)};
 hydrate(t,host);return t}
function closeTray(host,now){const o=host._tray;if(!o)return;host._tray=null;if(o.shell)o.shell.inert=false;o.t._off&&o.t._off();const end=()=>{o.t.remove();o.veil.remove()};
 if(now)return end();o.t.classList.remove('in');o.veil.classList.remove('in');setTimeout(end,still.matches?0:340);if(o.back&&o.back.isConnected)o.back.focus({preventScroll:true})}
const head=(t,p='',x=1)=>`<div class="top"><div><h2 class="t2">${t}</h2>${p?`<p class="lead" style="margin-top:6px">${p}</p>`:''}</div>${x?`<button class="x" data-a="close" aria-label="Close"><svg viewBox="0 0 18 18"><path d="m3 3 12 12M15 3 3 15"/></svg></button>`:''}</div>`;

/* Switch */
const toggle=(id,t,on)=>`<button type="button" class="switch row" role="switch" aria-checked="${!!on}" data-switch="${id}"><span class="t">${t}</span><span class="v on">${on?'On':'Off'}</span><span class="slot"><span class="rail"></span>${knob()}</span></button>`;
function wireSwitch(b,cb){const k=b.querySelector('.knob'),W=28;let on=b.getAttribute('aria-checked')=='true';place(k,on?W:0);
 b.onclick=()=>{on=!on;b.setAttribute('aria-checked',on);b.querySelector('.v').textContent=on?'On':'Off';spring({from:k._x,to:on?W:0,k:420,z:.72,on:x=>place(k,x)});buzz(8);cb(on)}}

/* Slide to confirm. Drag it, or press Enter. */
const slide=(a,t)=>`<button type="button" class="slide slot" data-slide="${a}" aria-label="${t}"><span class="say">Slide to ${t[0].toLowerCase()+t.slice(1)}</span>${knob(38,ICON.next)}</button>`;
function wireSlide(b,cb){const k=b.querySelector('.knob'),say=b.querySelector('.say');let x0=null,x=0,stop,done=false;const max=()=>b.clientWidth-64;
 const at=n=>{x=n;place(k,n);say.style.opacity=clamp(1-n/(max()*.45),0,1)};at(0);
 const finish=()=>{done=true;b.classList.add('go');buzz([10,30,14]);spring({from:x,to:max(),k:300,on:at,done:()=>setTimeout(()=>cb(b.dataset.slide),150)})};
 const nudge=()=>{stop=spring({from:0,to:0,v:210,k:210,z:.6,on:at})};b._hint=setTimeout(nudge,620);
 b.onpointerdown=e=>{if(done)return;clearTimeout(b._hint);stop&&stop();x0=e.clientX-x;b.setPointerCapture(e.pointerId)};
 b.onpointermove=e=>{if(x0!=null&&!done)at(clamp(e.clientX-x0,0,max()))};
 b.onpointerup=b.onpointercancel=()=>{if(x0==null||done)return;x0=null;if(x>max()*.86)finish();else if(x<4)nudge();else stop=spring({from:x,to:0,k:260,z:.8,on:at})};
 b.onclick=e=>{if(!done&&e.detail===0)finish()}}

/* Fins: one for each night */
const fins=d=>`<div class="fins" data-fins tabindex="0" role="slider" aria-label="Night" aria-valuemin="1" aria-valuemax="${d.length}">${d.map(n=>`<i class="${n.miss?'miss':''}" style="--h:${n.h}"></i>`).join('')}</div><div class="fbase"></div><div class="fread"><span></span><span></span></div>`;
function wireFins(f,d){const c=[...f.children],[a,b]=f.parentElement.querySelectorAll('.fread span');let i=-1;
 const sel=n=>{n=clamp(n,0,d.length-1);if(n==i)return;c[i]&&c[i].classList.remove('sel');i=n;c[i].classList.add('sel');a.textContent=d[i].day;b.textContent=d[i].miss?'No backup, no internet':d[i].n+' new files';f.setAttribute('aria-valuenow',i+1);f.setAttribute('aria-valuetext',a.textContent+', '+b.textContent)};sel(d.length-1);
 const mv=e=>{const r=f.getBoundingClientRect();sel(Math.floor((e.clientX-r.left)/r.width*d.length))};f.onpointermove=mv;f.onpointerdown=mv;f.onpointerleave=()=>sel(d.length-1);
 f.onkeydown=e=>{const s={ArrowLeft:-1,ArrowRight:1}[e.key];if(s){sel(i+s);e.preventDefault()}}}

/* Main switch */
class Nav{constructor(el,tabs,cb){this.el=el;this.i=0;
 el.innerHTML=`<div class="brand">KnurlOS<small>nas</small></div><div class="ctl"><div class="slot">${tabs.map(([k,n])=>`<button data-t="${k}" aria-label="${n}">${ico(k)}</button>`).join('')}${knob(36,' ')}</div><div class="nl" aria-hidden="true">${tabs.map(([k,n])=>`<span data-c="${k}">${n}</span>`).join('')}</div></div>`;
 this.tabs=tabs;this.k=el.querySelector('.knob');this.slot=el.querySelector('.slot');this.b=[...el.querySelectorAll('[data-t]')];this.c=[...el.querySelectorAll('.nl span')];this.c.forEach((s,i)=>s.onclick=()=>this.b[i].click());this.b.forEach((b,i)=>b.onclick=()=>{cb(tabs[i][0])});
 new ResizeObserver(()=>{if(this.slot.offsetWidth&&!this.busy){const[x,y]=this.pos(this.i);place(this.k,x,y)}}).observe(this.slot);this.mark()}
 pos(i){const b=this.b[i];return[b.offsetLeft+b.offsetWidth/2-24,b.offsetTop+b.offsetHeight/2-24]}
 mark(){this.b.forEach((b,i)=>i==this.i?b.setAttribute('aria-current','page'):b.removeAttribute('aria-current'));this.c.forEach((s,i)=>s.classList.toggle('on',i==this.i));this.k.querySelector('.ico').innerHTML=ICON[this.tabs[this.i][0]]}
 go(key){const i=this.tabs.findIndex(t=>t[0]==key);if(i==this.i)return;this.i=i;const x0=this.k._x||0,y0=this.k._y||0,[x,y]=this.pos(i);this.stop&&this.stop();this.busy=true;this.k.classList.add('bare');buzz(6);
  this.stop=spring({from:0,to:100,k:230,z:.86,on:n=>{place(this.k,x0+(x-x0)*n/100,y0+(y-y0)*n/100);if(n>72&&this.k.classList.contains('bare')){this.mark();this.k.classList.remove('bare')}},done:()=>{this.busy=false}})}
}
function toast(host,t,l='ok',act){host.querySelectorAll('.toast').forEach(e=>e.remove());const e=document.createElement('div');e.className='toast';e.setAttribute('role','status');e.innerHTML=led(l)+`<span></span>`;e.lastChild.textContent=t;if(act){const b=document.createElement('button');b.textContent=act[0];b.onclick=()=>{e.remove();act[1]()};e.append(b);e.classList.add('has')}host.append(e);void e.offsetHeight;e.classList.add('in');setTimeout(()=>{e.classList.remove('in');setTimeout(()=>e.remove(),340)},act?6000:2600)}
/* Two or three views of the same thing: a short slot, one screw. */
class Seg{constructor(el,o,v,cb){el.className='seg slot';el.setAttribute('role','radiogroup');el.innerHTML=o.map(([k,n])=>`<button type="button" role="radio" data-v="${k}" aria-label="${n}" title="${n}">${ico(k)}</button>`).join('')+knob(30,' ');const k=el.querySelector('.knob'),b=[...el.querySelectorAll('button')],pos=i=>4+i*40;let i=o.findIndex(x=>x[0]==v),off;
 const mark=()=>{b.forEach((x,j)=>x.setAttribute('aria-checked',j==i));k.querySelector('.ico').innerHTML=ICON[o[i][0]]};mark();requestAnimationFrame(()=>place(k,pos(i),4));
 b.forEach((x,j)=>x.onclick=e=>{e.stopPropagation();if(j==i)return;i=j;off&&off();k.classList.add('bare');off=spring({from:k._x,to:pos(j),k:380,z:.8,on:n=>place(k,n,4),done:()=>{mark();k.classList.remove('bare')}});cb(o[j][0])})}}
let HOOK={};
function hydrate(root,host){root.querySelectorAll('[data-switch]').forEach(b=>wireSwitch(b,on=>HOOK.switch&&HOOK.switch(b.dataset.switch,on)));root.querySelectorAll('[data-slide]').forEach(b=>wireSlide(b,a=>HOOK.slide&&HOOK.slide(a,host)));root.querySelectorAll('[data-fins]').forEach(f=>{if(!f._w){f._w=1;wireFins(f,NIGHTS)}})}
const NIGHTS=Array.from({length:30},(_,i)=>{const s=Math.abs(Math.sin(i*2.7)*Math.cos(i*1.3+.6)),n=i==29?214:Math.round(18+s*560),d=new Date(2026,11,2+i);return{day:d.getDate()+' December',n,h:Math.round(16+84*Math.min(1,n/560)),miss:i==16}});

/* Replace a disk: the picture does the work first, then you do it. The serial number on the label says which disk. */
const PLAY=i=>{const n=S.disks,d=DISKS[n],g=d.filter((x,j)=>j!=i).map(x=>x.sn);return['Shut down the server|Use Server, then Shut down. Wait until the lights go off.',`Find ${dn(i)}|The serial number on its label ends in ${d[i].sn}.${g.length==1?` The good disk ends in ${g[0]}.`:g.length?` The good disks end in ${g.slice(0,-1).join(', ')} and ${g.at(-1)}.`:''}`,`Take it out|${n==1?'Screws or a lever can hold it.':`Do not touch the other disk${n>2?'s':''}.`}`,'Put the new disk in its place|12 TB or larger.',pool().c>1?'Start the server and unlock it|Then tap Add the new disk on Home. The copy takes about a day, and the apps work during the copy.':'Start the server|Then tap Get files back on Home. The files come from the cloud backup.']};
function wireStage(t,ix=0){const st=t.querySelector('.stage');if(!st)return;const d=DISKS[S.disks],li=[...t.querySelectorAll('.steps .row')],ol=t.querySelector('.steps'),box=(l,c='')=>`<div class="disk ${c}"><span class="lab">${l}</span>${led()}</div>`;
 st.classList.toggle('many',d.length>2);st.innerHTML=d.map((x,i)=>`<div class="dr"><span>${x.n}</span><div class="slot">${box(x.sn)}${i==ix?box('New disk','new'):''}</div></div>`).join('');
 const all=[...st.querySelectorAll('.disk:not(.new)')],old=all[ix],neu=st.querySelector('.new'),OUT=520,PEEK=34;let on=true,run=0;
 const mv=(d,a,b,k=46)=>new Promise(r=>spring({from:a,to:b,k,on:x=>d.style.transform=`translateX(${x}px)`,done:r})),lamp=(e,s)=>e.querySelector('.led').className='led '+s;
 const now=i=>{ol.classList.toggle('play',i>=0);li.forEach((l,j)=>l.classList.toggle('now',i==j))};
 const reset=()=>{now(-1);all.forEach((e,i)=>lamp(e,i==ix?'bad':'ok'));old.classList.remove('find');old.style.transform='';neu.style.transform=`translateX(${OUT}px)`};
 const play=async()=>{const me=++run,ok=()=>on&&me==run;reset();if(still.matches){old.style.transform=`translateX(${PEEK}px)`;return}
  await wait(750);if(!ok())return;now(0);all.forEach(e=>lamp(e,''));await wait(1200);if(!ok())return;now(1);old.classList.add('find');await wait(1500);if(!ok())return;now(2);await mv(old,0,OUT,30);await wait(500);if(!ok())return;
  now(3);lamp(neu,'');await mv(neu,OUT,0,30);await wait(500);if(!ok())return;now(4);all.forEach((e,i)=>i!=ix&&lamp(e,'ok'));lamp(neu,pool().c>1?'warn wait':'ok');await wait(2400);if(!ok())return;reset();await wait(300);if(!ok())return;await mv(old,0,PEEK)};
 t._off=()=>{on=false};t.querySelector('[data-again]').onclick=play;requestAnimationFrame(play)}
