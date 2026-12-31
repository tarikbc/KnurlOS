/* Hermes in the panel. It answers and it proposes. The panel does the action, and only after your key or slide. */
const H={log:[],busy:false,off:{},jobs:JOBS};
const IDEAS=['What fills the disks?','Find photos of a sunset','Restart Immich','Stop win11 every night'];
const dups=()=>all().filter(x=>x.dup);
const hsteps=m=>m.steps&&m.steps.length?`<ul class="hs">${m.steps.map(([t,l])=>`<li>${led(l)}${esc(t)}</li>`).join('')}</ul>`:'';
const cardHTML=(m,i)=>{const c=m.card;if(!c)return '';const st=c.state;
 if(c.k=='bars')return bars(c.l(),c.max)+`<button class="lk" data-hgo="${i}">${ico('files')}Show in Files</button>`;
 if(c.k=='pics')return `<div class="hpics">${c.l.map((x,j)=>`<button data-hpic="${i},${j}" aria-label="${esc(x.n)}">${scene(x.v)}</button>`).join('')}</div>`;
 return `<div class="ask ${st||''}"><div class="hd">${led(st=='ok'?'ok':st=='run'?'warn wait':st=='no'?'':'warn')}<span>${st=='ok'?c.done:st=='run'?c.run:st=='no'?'Not done':c.t}</span></div>${st?'':`<p>${c.p}</p>${c.slide?slide('h'+i,c.slide):`<button class="key" data-hyes="${i}">${c.yes}</button>`}<div class="two">${c.see?`<button class="lk" data-hsee="${i}">${c.see}</button>`:''}<button class="lk" data-hno="${i}">Not now</button></div>`}</div>`};
const msg=(m,i)=>m.me?`<div class="msg me"><p>${esc(m.t)}</p></div>`:`<div class="msg he" id="m${i}">${hsteps(m)}<div class="mt">${m.t?m.t.split('\n').map(p=>`<p>${p}</p>`).join(''):''}</div>${m.done?cardHTML(m,i):''}</div>`;
const jrow=(j,i)=>row(j.n,j.d,j.on?j.x:'Paused',{i:j.i,l:j.on?'ok':'',a:`data-job="${i}"`});
const composer=()=>`<form class="field slot comp" data-ask><input id="hq" placeholder="Ask Hermes" aria-label="Ask Hermes" autocomplete="off" enterkeyhint="send"><button class="send" aria-label="Send">${knob(32,ICON.send)}</button></form>`;
const ideas=()=>`<div class="ideas">${IDEAS.map(t=>`<button class="chip" data-idea="${t}">${t}</button>`).join('')}</div>`;
const jobsLead=()=>{const p=H.jobs.filter(j=>!j.on).length;return p?`${H.jobs.length-p} jobs run, ${p} paused`:`${H.jobs.length} jobs run for you`};
function hermesHTML(){const n=H.log.length;
 const start=n?'':`<div class="hello">${wide()?`<span class="hk">${knob(40,ICON.hermes)}</span>`:''}<h2 class="t2">What do you want to know?</h2><p class="lead">Hermes reads the state of the server. Before it changes something, it asks you.</p>${ideas()}</div>`;
 const chat=`<div class="chat" id="hc" role="log" aria-label="Conversation" tabindex="0">${start}${H.log.map(msg).join('')}</div>`;
 if(wide())return `<div class="hm"><section class="hl"><h1 class="vh" tabindex="-1">Hermes</h1>${chat}<div class="cw">${composer()}</div></section><aside class="hr"><div class="hrow"><h2 class="t3">Jobs</h2><span class="t4" id="jl">${jobsLead()}</span></div><div id="jobs">${list(...H.jobs.map(jrow))}</div><h2 class="t3" style="margin-top:30px">Limits</h2>${list(row('What Hermes can do','And what it never does','',{i:'shield',a:'data-a="limits"'}))}</aside></div>`;
 return `<div class="hp"><div class="hrow"><h1 class="t1" tabindex="-1">Hermes</h1><div class="ibs"><button class="ib" data-a="limits" aria-label="What Hermes can do">${ico('shield')}</button></div></div>${n?'':list(row('Jobs',jobsLead(),'All good',{i:'clock',l:'ok',a:'data-a="jobs"'}))}${chat}</div>`}
const Hermes={
 paint(i){const e=$('#m'+i);if(!e)return;const t=document.createElement('div');t.innerHTML=msg(H.log[i],i);e.replaceWith(t.firstChild);hydrate($('#m'+i),app);Hermes.end()},
 end(){const c=wide()?$('#hc'):page;if(c)c.scrollTo({top:c.scrollHeight,behavior:still.matches?'auto':'smooth'})},
 async ask(t){t=t.trim();if(!t||H.busy)return;H.busy=true;H.log.push({me:1,t});const m={t:'',steps:[]},i=H.log.push(m)-1;if(S.tab!='hermes'){S.tab='hermes';draw('fwd')}else draw();Hermes.end();
  const spin=()=>{const k=$('.send .turn',app);if(!H.busy||still.matches)return;if(k){H.a=(H.a||0)+4;k.style.transform=`rotate(${H.a}deg)`}requestAnimationFrame(spin)};spin();
  const r=reply(norm(t));for(const s of r.steps){m.steps.push([s,'warn wait']);Hermes.paint(i);await wait(650);m.steps.at(-1)[1]='ok'}Hermes.paint(i);await wait(180);
  const w=r.t.split(/(?<= )/);for(let k=1;k<=w.length;k++){m.t=w.slice(0,k).join('');const e=$(`#m${i} .mt`);if(e)e.innerHTML=m.t.split('\n').map(p=>`<p>${p}</p>`).join('');if(k%6==0)Hermes.end();await new Promise(z=>setTimeout(z,still.matches?0:24))}
  m.card=r.card;m.done=1;H.busy=false;Hermes.paint(i)},
 async yes(i){const m=H.log[i],c=m.card;if(c.run){c.state='run';Hermes.paint(i);await wait(1900)}c.state='ok';c.go&&c.go();Hermes.paint(i);if(c.k=='job'){const e=$('#jobs');if(e)e.innerHTML=list(...H.jobs.map(jrow));const l=$('#jl');if(l)l.textContent=jobsLead()}buzz(10)}
};
function reply(q){const im=APPS[0],win=APPS[7];
 if(/fill|space|disk|storage|big|espac/.test(q))return{steps:['Read the size of the folders'],t:`Time Machine uses the most space: 3.1 TB of 5.6 TB. You have ${n1(pool().free)} TB free, so nothing is urgent.`,card:{k:'bars',l:()=>ROOT.c.filter(x=>sizeOf(x)).sort((a,b)=>sizeOf(b)-sizeOf(a)),max:3.1e6,at:ROOT}};
 if(/photo|foto|picture|sunset|find/.test(q)){const l=all().filter(x=>x.k=='photo'&&[0,4,6,7].includes(x.v)).slice(0,4);return{steps:['Ask Immich for “sunset”','Match the files on the disk'],t:`I found ${l.length} photos. Tap one to see it in its folder.`,card:{k:'pics',l}}}
 if(/copies|two times|duplicat|dup/.test(q))return dupReply();
 if(/win11|night|noite|every/.test(q))return H.jobs.some(j=>j.n=='Stop win11')?{steps:['Read the jobs'],t:'That job is already in the list. It runs every night at 23:00.'}:{steps:['Read the memory of the virtual machines'],t:`win11 needs ${fmem(win.m)} of memory when it is on. If you stop it at 23:00, Immich has more memory at night.`,card:{k:'job',t:'Add this job?',p:'“Stop win11”, every night at 23:00. You can pause it in Jobs.',yes:'Add the job',done:'The job “Stop win11” is in the list',go(){H.jobs.push({n:'Stop win11',i:'vm',d:'Every night',x:'23:00',on:1})}}};
 if(/immich|restart|slow|reinici/.test(q))return{steps:['Read the state of Immich','Read the last lines of its log'],t:`Immich works. It uses ${fmem(im.m)} and the log shows no errors. A restart takes about 20 seconds, and Photos does not answer during that time.`,card:{k:'act',t:'Restart Immich?',p:'Hermes waits for you.',slide:'Restart Immich',run:'Immich restarts',done:'Immich runs again'}};
 return{steps:[],t:'This is a mockup, so I know only a few examples. Try one of these: '+IDEAS.map(x=>`“${x}”`).join(', ')+'.'}}
const dupReply=()=>{const l=dups(),s=l.reduce((a,x)=>a+sizeOf(x),0);return l.length?{steps:['Compare the files in Films'],t:`${l.length} files exist two times in Films. The copies use ${fsize(s)}.`,card:{k:'act',t:`Move ${l.length} copies to the trash?`,p:'They stay in the trash for 30 days.',yes:'Move to the trash',see:'See the files',done:`${l.length} copies are in the trash`,go(){Files.move(dups().filter(x=>x.p!==TRASH),TRASH,'moved to the trash')}}}:{steps:['Compare the files'],t:'No file exists two times now.'}};
function jobTray(j){tray(head(j.n,j.d)+`<div style="margin-top:14px">${list(row('State','',j.on?'Runs':'Paused',{l:j.on?'ok':'',on:1}),row('Next time','',j.on?j.x:'Not planned',{on:1}),row('Last time','No errors','Today, 11:30',{on:1}))}</div><div class="keys"><button class="key" data-jr>Run now</button><button class="key alt" data-jp>${j.on?'Pause':'Start again'}</button></div>`,j.n);const t=app._tray.t;
 const re=()=>{const e=$('#jobs',page);if(e)e.innerHTML=list(...H.jobs.map(jrow));const l=$('#jl');if(l)l.textContent=jobsLead()};
 $('[data-jr]',t).onclick=()=>{closeTray(app);say(j.n+' runs now')};$('[data-jp]',t).onclick=()=>{j.on=j.on?0:1;closeTray(app);re();if(!$('#jobs',page))draw();say(j.n+(j.on?' runs again':' is paused'),j.on?'ok':'')}}
