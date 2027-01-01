// The calls to the panel.

const patience = 20000 // ms

// "é" can be one character or two. Both ways must give the same password.
// A disk key can contain combining characters and leading or trailing spaces.
// Preserve those exact bytes, including for an existing recovery key.
const sameForm = (name, value) => typeof value == 'string' && !['secret','next','appPassword','url'].includes(name) ? value.normalize('NFC') : value

// call asks the panel. With a body it is a POST. It never throws: without a
// connection the status is 0.
export async function call(path, body, limit = patience) {
  const options = {cache: 'no-store', signal: AbortSignal.timeout(limit)}
  // A storage request may carry an owner password or disk key.
  if (path.startsWith('/api/storage')) {
    options.mode = 'same-origin'
    options.redirect = 'error'
  }
  if (body) {
    options.method = 'POST'
    options.headers = {'Content-Type': 'application/json'}
    options.body = JSON.stringify(body, sameForm)
  }
  try {
    const r = await fetch(path, options)
    const text = await r.text()
    return {ok: r.ok, status: r.status, data: r.ok && !text ? {} : parse(text, r.ok)}
  } catch {
    return {ok: false, status: 0, data: {}}
  }
}

// A good answer must be JSON. A bad one can come from something between us and the panel.
function parse(text, must) {
  try {
    return JSON.parse(text)
  } catch (fault) {
    if (must) throw fault
    return {}
  }
}
