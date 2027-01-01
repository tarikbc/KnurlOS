// The owner decides when the phone, mail service or outside check may
// receive a message. Acceptance by a service never claims receipt.
import {call} from './api.js'
import {at, moment} from './format.js'
import {back, field, form, link, note, passwordField, problem} from './form.js'
import {list, row, section} from './parts.js'
import {h, led, t} from './ui.js'

const lead = (text, light) => h('p', {class: 'lead'}, light && led(light), h('span', {}, text))
const headline = text => h('h2', {tabIndex: -1, class: 'alert-heading'}, text)
const btn = (text, onclick, style = '') => h('div', {class: 'keys'}, h('button', {class: `key ` + style, type: 'button', onclick}, text))
const owner = panel => h('input', {name:'name', value:panel.person.name, autocomplete:'username', hidden:true})
const password = () => passwordField('password', t('setup.you.password'), 'current-password')
const auth = panel => [owner(panel),password()]
const remember = id => {
  try { if (id) localStorage.setItem('alertDevice', id); else localStorage.removeItem('alertDevice') } catch {}
}
const here = () => { try { return localStorage.getItem('alertDevice') } catch { return null } }
const time = value => at(moment(value))
const status = c => !c ? t('alerts.off') : c.problem ? t(`alerts.problem.${c.problem}`)
  : c.confirmed ? t('alerts.on') : t('alerts.pending')
const failure = answer => answer.data.error == 'invalid_destination' ? {text:t('alerts.invalid')}
  : answer.data.error == 'signin_wrong' ? {field:'password',text:t('error.password_wrong')} : problem(answer)

async function load(panel, a) {
  const [settings, signal] = await Promise.all([call('/api/alerts'), call('/api/signal')])
  if (!panel.active() || panel.alerts !== a) return
  if (settings.status == 401 || signal.status == 401) return panel.out()
  a.loading = false
  if (settings.ok && signal.ok) {
    a.channels = settings.data.channels ?? []
    a.publicKey = settings.data.publicKey
    a.signal = signal.data
  } else a.error = true
  panel.draw()
}

function show(panel, page = '', channel = null) {
  if (!panel.active()) return
  const a = panel.alerts
  if (!a) return
  a.page = page
  a.channel = channel
  panel.draw()
  document.querySelector('.alert-heading, .inner h1')?.focus({preventScroll:true})
  scrollTo(0,0)
}

function refresh(panel) {
  panel.alerts = null
  panel.draw()
}

function overview(panel, a) {
  const current = a.channels.find(c => c.id == here())
  const mail = a.channels.find(c => c.kind == 'email')
  const signal = a.signal
  const device = c => show(panel, c ? 'channel' : 'allow', c)
  return [lead(t('alerts.lead')), list(
    row({before:'phone', title:t('alerts.device'), text:status(current), open:()=>device(current)}),
    row({before:'mail', title:t('alerts.mail'), text:mail ? mail.destination : t('alerts.off'), value:mail && status(mail), open:()=>show(panel,mail?'channel':'mail',mail)}),
    row({before:'net', title:t('alerts.signal'), text:signal.enabled ? signal.problem ? t('alerts.silent') : t('alerts.sending') : t('alerts.silence'), open:()=>show(panel,signal.enabled?'sent':'signal')})
  ), a.channels.some(c=>c!=current&&c!=mail) && section(t('alerts.others'),list(a.channels.filter(c=>c!=current&&c!=mail).map(c=>
    row({before:c.kind=='push'?'phone':'mail',title:c.destination,text:status(c),open:()=>device(c)}))))]
}

async function change(panel, action, body) {
  const result = await call('/api/alerts/' + action, body, 30000)
  if (!result.ok) return failure(result)
  if (action == 'remove') {
    if (body.id == here()) {
      remember('')
      try {
        const worker = await navigator.serviceWorker?.getRegistration()
        const sub = await worker?.pushManager?.getSubscription()
        await sub?.unsubscribe()
      } catch { /* The gate already removed the destination. */ }
    }
    refresh(panel)
  } else {
    if (action == 'subscribe') remember(result.data.id)
    show(panel, 'channel', result.data)
  }
}

function allow(panel, a) {
  const no = link(t('alerts.later'),()=>show(panel))
  if (!panel.safe) return [headline(t('alerts.device')), lead(t('phone.first')),
    btn(t('alerts.address'),()=>panel.go('server','address')), no]
  if (/iPhone|iPad|iPod/.test(navigator.userAgent) && !navigator.standalone && !matchMedia('(display-mode: standalone)').matches)
    return [headline(t('alerts.install')),lead(t('phone.iphone.text')),note(t('phone.after')),no]
  if (!window.Notification || !window.PushManager || !navigator.serviceWorker || !a.publicKey)
    return [headline(t('alerts.unavailable')),lead(t('alerts.browser')),link(t('alerts.instead'),()=>show(panel,'mail')),no]
  return [headline(t('alerts.allow')), lead(t('alerts.next')), h('div',{class:'note'},led('warn'),h('span',{},h('b',{},t('alerts.example')),h('span',{},t('alerts.locked')))),
    note(t('alerts.topics')), form(t('alerts.permit'), auth(panel), async ({password})=>{
      if (!password) return {field:'password',text:t('signin.nopassword')}
      try {
        // The permission call must start directly in the owner's tap.
        if (await Notification.requestPermission() != 'granted') return show(panel,'blocked')
        const worker = await navigator.serviceWorker.getRegistration()
        if (!worker?.active) return {text:t('alerts.browser')}
        const base = a.publicKey.replace(/-/g,'+').replace(/_/g,'/')
        const key = Uint8Array.from(atob(base), c=>c.charCodeAt(0))
        const subscription = await worker.pushManager.getSubscription() ?? await worker.pushManager.subscribe({userVisibleOnly:true,applicationServerKey:key})
        const bad = await change(panel,'subscribe',{password,subscription:subscription.toJSON()})
        if (bad) return bad
      } catch {return {text:t('alerts.browser')}}
    },[no])]
}

function mail(panel) {
  return [headline(t('alerts.emailTitle')),lead(t('alerts.emailIntro')), note(t('alerts.emailPrivacy')),
    form(t('alerts.sendEmail'), [
      owner(panel), field('to', t('alerts.to'), {type:'email',autocomplete:'email'}),
      field('host',t('alerts.host'),{autocomplete:'off'}), note(t('alerts.tls')),
      field('username', t('alerts.account'),{type:'email',autocomplete:'off'}),
      passwordField('appPassword',t('alerts.appPassword'),'off'), password()
    ],({to,host,username,appPassword,password})=>change(panel,'email',{to,host,username,appPassword,password}))]
}

function channel(panel,c) {
  const email = c.kind == 'email', id=c.id
  const received = email ? t('alerts.emailOn') : t('alerts.enabled')
  const pending = email ? t('alerts.inbox') : t('alerts.arrived')
  const disable = email ? t('alerts.emailOff') : t('alerts.disable')
  const confirmed = c.confirmed && !c.problem
  return [headline(c.problem ? t('alerts.cannotSend') : confirmed ? received : pending),
    lead(c.destination, c.problem ? 'warn' : confirmed ? 'ok' : null),
    c.problem ? note(status(c)) : c.accepted && note(t('alerts.accepted',{time:time(c.accepted)})),
    !c.problem && c.accepted && !confirmed && form(t('alerts.received'),[],()=>change(panel,'confirm',{id}),[link(t('alerts.notReceived'),()=>show(panel,'manage',c))]),
    (confirmed || c.problem || !c.accepted) && manage(panel,c,disable)]
}

function manage(panel,c,remove = t('alerts.remove')) {
  const id=c.id
  return [form(remove,auth(panel),({password})=>change(panel,'remove',{id,password})),
    link(t('alerts.retest'),()=>show(panel,'test',c))]
}

async function changeSignal(panel, action, {url,password}) {
  const result = await call('/api/signal', {action,url,password},30000)
  if (!result.ok) return failure(result)
  if (!panel.active() || !panel.alerts) return
  panel.alerts.signal = result.data
  show(panel, action=='stop' ? 'clear' : 'sent')
}

function signal(panel) {
  return [headline(t('alerts.ifStops')),lead(t('alerts.noPower')),
    list(row({before:'clock',title:t('alerts.minute'),text:t('alerts.noNames')}),row({before:'net',title:t('alerts.five'),text:t('alerts.outside')})),
    note(t('alerts.schedule')),form(t('alerts.sendSignal'),[
      owner(panel),passwordField('url',t('alerts.private'),'off'),note(t('alerts.privateNote')),password()
    ],values=>changeSignal(panel,'set',values))]
}

export function alertsScreen(panel) {
  if (!panel.alerts) {
    panel.alerts = {loading:true, page:''}
    load(panel,panel.alerts)
  }
  const a=panel.alerts, c=a.channel, s=a.signal
  if (a.loading) return note(t('page.loading'))
  if (a.error) return [lead(t('error.gate_down'),'warn'),btn(t('key.again'),()=>refresh(panel))]
  const pages = {
    allow:()=>allow(panel,a),
    blocked:()=>[headline(t('alerts.blocked')),lead(t('alerts.settings')),btn(t('alerts.recheck'),()=>show(panel,'allow')),link(t('alerts.instead'),()=>show(panel,'mail'))],
    mail:()=>mail(panel),
    channel:()=>channel(panel,c),
    manage:()=>[headline(t('alerts.manage')),lead(t('alerts.notes')),manage(panel,c)],
    test:()=>[headline(t('alerts.retest')),form(t('alerts.retest'),auth(panel),({password})=>change(panel,'test',{id:c.id,password}))],
    signal:()=>signal(panel),
    sent:()=>[headline(s.problem?t('alerts.silent'):s.accepted?t('alerts.sent'):t('alerts.noReply')),lead(s.accepted?t('alerts.last',{time:time(s.accepted)}):t('alerts.noReply'),s.problem?'warn':s.accepted?'ok':null),
      note(t('alerts.confirmOutside')),s.problem && form(t('key.again'),auth(panel),values=>changeSignal(panel,'test',values)),
      btn(t('alerts.stop'),()=>show(panel,'stop'),'second')],
    stop:()=>[headline(t('alerts.stopAsk')),lead(t('alerts.pause')),form(t('alerts.stopNow'),auth(panel),values=>changeSignal(panel,'stop',values)),link(t('alerts.keep'),()=>show(panel,'sent'))],
    clear:()=>[headline(t('alerts.offNow')),lead(t('alerts.noMore')),btn(t('alerts.back'),()=>refresh(panel))],
  }
  return h('div',{class:'alerts','data-key':a.page+(c?.id??'')+(c?.confirmed??'')+(c?.problem??'')},
    a.page && back(()=>refresh(panel)), a.page ? pages[a.page]() : overview(panel,a))
}
