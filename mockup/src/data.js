/* Example content. No private data: neutral names, free films (Blender) and free music (Open Goldberg). */
const NOW=new Date(2026,11,31,11,32);
const D=(n,s,d,c,x)=>({n,k:'dir',s,d,c:c||[],...x}),X=(n,s,d,x)=>({n,k:kindOf(n),s,d,...x});
const EXT={jpg:'photo',jpeg:'photo',heic:'photo',png:'photo',gif:'photo',mp4:'video',mov:'video',mkv:'video',mp3:'music',m4a:'music',flac:'music',wav:'music',md:'text',txt:'text',pdf:'text',zip:'zip',gz:'zip',dmg:'zip',iso:'zip'};
function kindOf(n){return EXT[n.split('.').pop().toLowerCase()]||'file'}
const KIND={dir:'Folder',photo:'Photo',video:'Video',music:'Song',text:'Document',zip:'Archive',file:'File'};
const ROOT=D('Server',0,'2026-12-31',[
 D('Alex',1.6e6,'2026-12-31',[
  D('Travel',9800,'2026-12-28',[D('Maps',4100,'2026-12-28'),
   D('Best of 2026',2200,'2026-12-28',[X('IMG_1187.jpg',4.2,'2026-08-14',{v:0}),X('IMG_1204.jpg',3.8,'2026-08-14',{v:1}),X('IMG_1342.jpg',5.1,'2026-09-02',{v:2}),X('IMG_1360.jpg',4.4,'2026-09-02',{v:3}),X('IMG_1518.jpg',4.9,'2026-10-19',{v:4}),X('IMG_1601.jpg',3.2,'2026-11-07',{v:5}),X('IMG_1655.jpg',4.7,'2026-11-21',{v:6}),X('MOV_0098.mov',412,'2026-08-14',{v:1,t:94}),X('MOV_0113.mov',688,'2026-10-19',{v:4,t:151})]),
   D('Notes',640,'2026-12-28'),D('2025',2600,'2026-12-28',[X('IMG_0412.jpg',3.1,'2025-03-22',{v:7}),X('IMG_0455.jpg',3.6,'2025-05-11',{v:2}),X('IMG_0498.jpg',2.9,'2025-07-30',{v:0})]),X('Packing list.md',.09,'2026-09-16')]),
  D('Syncthing',84000,'2026-12-31'),D('Locked',12000,'2026-12-20',[],{lock:1}),
  D('Media',277000,'2026-12-29',[D('Series',193000,'2026-12-29'),D('Films',52900,'2026-12-29',[X('Big Buck Bunny.mp4',5200,'2026-12-27',{v:2,t:596}),X('Charge.mp4',2800,'2026-12-27',{v:5,t:264}),X('Cosmos Laundromat.mkv',8200,'2026-12-27',{v:3,t:730}),X('Elephants Dream.mp4',3900,'2026-12-27',{v:4,t:654}),X('Sintel.mkv',9300,'2026-12-27',{v:6,t:888}),X('Sintel (1).mkv',9300,'2026-12-28',{v:6,t:888,dup:1}),X('Spring.mp4',2300,'2026-12-27',{v:1,t:464}),X('Sprite Fright.mp4',3700,'2026-12-27',{v:0,t:630}),X('Tears of Steel.mkv',4100,'2026-12-27',{v:7,t:734}),X('Tears of Steel (1).mkv',4100,'2026-12-28',{v:7,t:734,dup:1})]),
   D('Music',31000,'2026-12-29',[D('Open Goldberg Variations',412,'2026-12-29',[X('01 Aria.flac',14,'2026-12-29',{t:301}),X('02 Variation 1.flac',7.3,'2026-12-29',{t:115}),X('03 Variation 2.flac',6.6,'2026-12-29',{t:98}),X('04 Variation 3.flac',8.2,'2026-12-29',{t:121})]),D('Jazz',9400,'2026-12-29'),D('Rock',12100,'2026-12-29')])],{nc:1})],{i:'person'}),
 D('Family',700000,'2026-12-24',[D('Photos',610000,'2026-12-24'),D('Documents',1800,'2026-12-02')],{i:'people'}),
 D('Time Machine',3.1e6,'2026-12-31',[],{i:'clock',nc:1,sys:'A MacBook writes its backups here. Do not change the files by hand.'}),
 D('Apps',73000,'2026-12-31',[D('Immich',61000,'2026-12-31'),D('OpenJournal',210,'2026-12-30'),D('Livesync',1900,'2026-12-31')],{i:'apps'}),
 D('VMs',127000,'2026-12-31',[X('dev.qcow2',78000,'2026-12-31'),X('win11.qcow2',49000,'2026-12-19')],{i:'vm',nc:1}),
 D('Trash',0,'2026-12-31',[],{i:'trash',trash:1})]);
(function link(p){p.c.forEach(x=>{x.p=p;if(x.c)link(x)});if(p!==ROOT)p.s=Math.max(0,p.s-p.c.reduce((a,x)=>a+sizeOf(x),0))})(ROOT);
function sizeOf(x){return x.c?x.s+x.c.reduce((a,y)=>a+sizeOf(y),0):x.s}
const TRASH=ROOT.c[5];
const n1=n=>n>=100?Math.round(n):n>=9.95?Math.round(n):n.toFixed(1).replace('.0','');
const fsize=m=>m<=0?'Empty':m>=1e6?n1(m/1e6)+' TB':m>=1000?n1(m/1000)+' GB':m>=1?n1(m)+' MB':Math.max(1,Math.round(m*1000))+' KB';
const fdate=s=>{const d=new Date(s+'T12:00'),k=Math.round((new Date(2026,11,31,12)-d)/864e5);return k<=0?'Today':k==1?'Yesterday':d.getDate()+' '+['Jan','Feb','Mar','Apr','May','Jun','Jul','Aug','Sep','Oct','Nov','Dec'][d.getMonth()]+(d.getFullYear()==2026?'':' '+d.getFullYear())};
const ftime=t=>{t=Math.max(0,Math.round(t));const h=Math.floor(t/3600),m=Math.floor(t/60)%60,s=String(t%60).padStart(2,'0');return h?`${h}:${String(m).padStart(2,'0')}:${s}`:`${m}:${s}`};

const APPS=[{n:'Immich',mk:'immich',d:'Photos and videos',on:1,m:1.1,up:1,open:1},{n:'Syncthing',mk:'syncthing',d:'Folder sync',on:1,m:.1,open:1},{n:'OpenJournal',mk:'journal',d:'Journal',on:1,m:.01,open:1},{n:'Stremio',mk:'stremio',d:'Video streaming',on:1,m:.01,open:1},{n:'Livesync',mk:'obsidian',d:'Notes sync for Obsidian',on:1,m:.12},{n:'Automations',mk:'jobs',d:'Pages of your scheduled jobs',on:1,m:.02,open:1},{n:'dev',mk:'debian',d:'Virtual machine, Debian 13',on:1,m:8,vm:1,open:1},{n:'win11',mk:'windows',d:'Virtual machine, Windows 11',on:0,m:5,vm:1,open:1}];
const RAM=16,SYS=1.4;const fmem=g=>g>=1?g.toFixed(1).replace('.0','')+' GB':Math.round(g*1000)+' MB';
/* The disks of the example server: one, two or four. In the real panel this comes from the server. */
const DISKS={1:[{n:'Disk',sn:'7HV3',t:38}],2:[{n:'Disk 1',sn:'9M2P',t:40},{n:'Disk 2',sn:'4K7D',t:42}],4:[{n:'Disk 1',sn:'9M2P',t:38},{n:'Disk 2',sn:'4K7D',t:39},{n:'Disk 3',sn:'7HV3',t:41},{n:'Disk 4',sn:'2QX8',t:40}]};
const BAD={1:0,2:1,4:2},TB=12;
const LAY={one:{c:1,n:'One copy',r:'No RAID'},two:{c:2,n:'Two copies',r:'RAID 1'},three:{c:3,n:'Three copies',r:'RAID 1C3'}};
const pool=()=>{const n=S.disks,c=LAY[S.lay].c,size=n*TB/c,used=S.fresh?0:5.6;return{n,c,size,used,free:size-used,per:used*c/n}};
const dn=i=>S.disks<2?'the disk':DISKS[S.disks][i].n.toLowerCase();
const copyLine=()=>{const{n,c}=pool();return c==1?(n==1?'This server has one copy of each file.':'Each file is on one disk only.'):c==2?(n==2?'Both disks hold the same files.':'Each file is on two disks.'):'Each file is on three disks.'};
const LOSS=[['Time Machine','3.1 TB','clock'],['Media','277 GB','nocloud'],['Virtual machines','127 GB','vm']];
const JOBS=[{n:'Inbox',i:'mail',d:'Every 2 minutes',x:'11:34'},{n:'Watch for updates',i:'watch',d:'Every hour',x:'12:05'},{n:'Bills',i:'bill',d:'09:00 and 18:00',x:'18:00'},{n:'Photo digest',i:'photo',d:'Every day',x:'20:00'},{n:'Reminders',i:'bell',d:'Every day',x:'Tomorrow, 09:10'},{n:'Tidy the downloads',i:'files',d:'Every week',x:'Monday, 09:20'},{n:'Health of the disks',i:'health',d:'Every week',x:'Sunday, 02:00'},{n:'Month report',i:'text',d:'Day 2 of each month',x:'2 Jan, 10:00'}].map(j=>({...j,on:1}));

/* Small drawn pictures in place of private photos. */
const SCN=[['#f6b27a','#fbe2b8','#c0584a','#6d2f3c','#fff1c9',84,30],['#8fc7e8','#e6f3f7','#2f7f9f','#1c4f6b','#ffffff',30,22],['#b9d6c2','#eef4e4','#4f8a5f','#254a36','#fff8dc',70,24],['#33416e','#8a6fa0','#222a4d','#12172e','#f4ecd2',88,20],['#e98f8f','#f8d9b0','#8b4a6b','#43264a','#fff3d6',52,42],['#cfd9e2','#f4f7f9','#8fa3b5','#566a7d','#ffffff',26,26],['#5b7fd1','#f2b8a0','#3a4a8c','#20264d','#ffe9c4',60,44],['#e3cf9d','#faf0d3','#b98b4e','#7a5530','#fffaf0',86,24]];
const scene=(v=0)=>{const[a,b,c,d,e,x,y]=SCN[v%8],w=v%3;return `<svg class="scn" viewBox="0 0 120 90" preserveAspectRatio="xMidYMid slice" aria-hidden="true" style="background:linear-gradient(${a},${b} 70%)"><circle cx="${x}" cy="${y}" r="8" fill="${e}"/>${w==1?`<path d="M0 56h120v34H0z" fill="${c}"/><path d="M0 70q15-5 30 0t30 0 30 0 30 0v20H0z" fill="${d}"/>`:w==2?`<path d="M0 60 28 34l20 18 22-26 50 38v26H0z" fill="${c}"/><path d="M0 74 34 56l30 14 26-10 30 14v16H0z" fill="${d}"/>`:`<path d="M0 62q30-22 60-8t60-6v42H0z" fill="${c}"/><path d="M0 76q34-14 66-3t54-4v21H0z" fill="${d}"/>`}</svg>`};
