/* Sign in on a new phone or computer, and the way back after a forgotten password.
   Before the sign-in the panel shows nothing about the server. */
const SI={v:'in',n:0,end:0,t:0,name:'Alex'},HELD=['signin','hello'];
const SICMD='sudo knurlos code';
const siText=()=>S.state=='hello'?[`Hello, ${esc(SI.name)}`,'You are signed in. This version cannot show your server yet.','ok']:SI.v=='forgot'?['Get back in','On the server, type this command. It shows a code.']:SI.v=='off'?['Cannot reach the server','Check that your device is in the home network.','']:['Sign in',''];
const SIBODY={
 face:()=>ukeys('Sign in with this device')+`<button type="button" class="lk" data-u="back">Use the password</button><p class="t4">This example uses no real passkey.</p>`,
 in:()=>fld('u1','Username','autocomplete="username" autocapitalize="off"')+`<div style="height:18px"></div>`+fld('u2','Password','type="password" autocomplete="current-password" placeholder=" "','<button type="button" data-u="show" data-for="u2">Show</button>')+uerr+ukeys('Sign in')+`<button type="button" class="lk" data-u="face">Sign in with this device</button><button type="button" class="lk" data-u="forgot" id="lost">I forgot the password</button>`,
 forgot:()=>fld('u1','Code','autocomplete="one-time-code" maxlength="7" style="text-transform:uppercase;letter-spacing:.12em" placeholder=" "')+`<div style="height:18px"></div>`+fld('u2','New password','type="password" autocomplete="new-password" placeholder=" "','<button type="button" data-u="show" data-for="u2">Show</button>')+uerr+ukeys('Save the new password')+`<p class="t4" style="margin-top:12px">This signs out all your devices. It also removes your passkeys from the server.</p>`,
 off:()=>ukeys('Try again')};
const signinHTML=()=>{const hi=S.state=='hello',v=hi?'hello':SI.v,[t,p,l]=siText();return `<div class="home shut signin i-${v}"><header class="head"><div class="mark">${knob(30)}<span>KnurlOS</span></div><h1 class="t1" tabindex="-1">${t}</h1>${p?`<p class="lead">${l!=null?led(l):''}<span>${p}</span></p>`:''}${v=='forgot'?`<div class="cmdl"><code>${SICMD}</code></div>`:''}</header><div class="aside">${hi?`<div class="keys"><button class="key alt" data-u="out">Sign out</button></div>`:`<form class="form" id="uf" novalidate>${SIBODY[v]()}</form>${v=='forgot'?`<button class="lk bk" data-u="back">${chev('l')}Back</button>`:''}`}</div></div>`};
/* the screw: one and a half turns when it opens, a rattle when it does not */
const siTurn=o=>{const k=$('.mark .turn',page);return new Promise(r=>k?spring({...o,on:n=>k.style.transform=`rotate(${n}rad)`,done:r}):r())};
const siGo=(v,st='signin',d='fwd')=>{SI.v=v;S.state=st;draw(d,{serve:st=='normal'});const i=$('#u1');(i&&wide()?i:$('.t1',page)).focus({preventScroll:true})};
const siSecs=()=>Math.ceil((SI.end-Date.now())/1000);
function siWait(){clearInterval(SI.t);const k=$('#uf .key'),e=$('#ue');if(!k||S.state!='signin'||SI.v!='in')return;
 const step=()=>{const n=siSecs();if(!e.isConnected)return clearInterval(SI.t);if(n<1){clearInterval(SI.t);SI.end=0;e.hidden=true;k.disabled=false;return}k.disabled=true;e.hidden=false;e.classList.add('hold');e.innerHTML=led('warn')+`<span>Too many wrong tries. Wait ${n==1?'1 second':n+' seconds'}, then try again.</span>`};
 step();e.setAttribute('aria-live','off');SI.t=setInterval(step,500)}
function wireSignin(){const f=$('#uf');
 $$('[data-u]',page).forEach(b=>b.onclick=e=>{e.stopPropagation();const a=b.dataset.u;if(a=='face')siGo('face');else if(a=='forgot')siGo('forgot');else if(a=='back')siGo('in','signin','back');else if(a=='out')siGo('in','signin','back');else{const i=$('#u2');i.type=i.type=='password'?'text':'password';b.textContent=i.type=='password'?'Show':'Hide';i.focus()}});
 if(!f)return;if(SI.end>Date.now())siWait();
 const err=(t,id)=>{const e=$('#ue'),i=$('#'+id);$$('input',f).forEach(x=>x.removeAttribute('aria-invalid'));e.hidden=false;e.classList.remove('hold');e.innerHTML=led('bad')+`<span>${t}</span>`;i.setAttribute('aria-invalid','true');i.setAttribute('aria-describedby','ue');i.focus();i.select()};
 const into=async t=>{SI.n=0;const k=$('.key',f);k.disabled=true;buzz(8);siTurn({from:0,to:-9.4,k:90});await wait(520);if(S.state!='signin')return;S.since=Date.now();siGo('in','normal');t&&say(t)};
 f.onsubmit=e=>{e.preventDefault();e.stopPropagation();if(SI.v=='off'||SI.v=='face')return into();const a=$('#u1').value.trim(),b=$('#u2').value;
  if(SI.v=='forgot'){if(!a)return err('Type the code first.','u1');if(b.length<8)return err('Use 8 or more characters for the password.','u2');if(/^wrong$/i.test(a))return err('That is not the code. Tries left: 9.','u1');return into('The new password is saved')}
  if(!a)return err('Type your username first.','u1');if(!b)return err('Type the password first.','u2');
  if(b=='wrong'){buzz([20,40,20]);siTurn({from:0,to:0,v:14,k:900,z:.16});if(++SI.n>=5){SI.n=4;SI.end=Date.now()+3e4;return siWait()}return err('The username or the password is not correct.','u2')}
  SI.name=a;into()}}
