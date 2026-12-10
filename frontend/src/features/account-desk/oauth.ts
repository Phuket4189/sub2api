const authorizeEndpoint = 'https://auth.openai.com/oauth/authorize'
const callbackEndpoint = 'http://localhost:1455/auth/callback'
const secretKeys = ['access_token', 'refresh_token', 'id_token', 'token', 'code_verifier']

function endpointMatches(url: URL, endpoint: string) {
  return `${url.origin}${url.pathname}` === endpoint && !url.username && !url.password && !url.hash
}

function unique(params: URLSearchParams, key: string) {
  const values = params.getAll(key)
  return values.length === 1 && values[0].trim() ? values[0] : null
}

export function readAuthorizationLink(raw: string) {
  try {
    const url = new URL(raw)
    const params = url.searchParams
    const state = unique(params, 'state')
    if (!endpointMatches(url, authorizeEndpoint) || !state ||
      unique(params, 'redirect_uri') !== callbackEndpoint ||
      unique(params, 'response_type') !== 'code' ||
      [...secretKeys, 'code'].some(key => params.has(key))) return null
    return { href: url.href, state }
  } catch {
    return null
  }
}

export function readCallback(raw: string, expectedState: string) {
  try {
    const url = new URL(raw)
    const state = unique(url.searchParams, 'state')
    const code = unique(url.searchParams, 'code')
    if (!endpointMatches(url, callbackEndpoint) || !code || !state || state !== expectedState ||
      [...secretKeys, 'error'].some(key => url.searchParams.has(key))) return null
    return { code, state }
  } catch {
    return null
  }
}
