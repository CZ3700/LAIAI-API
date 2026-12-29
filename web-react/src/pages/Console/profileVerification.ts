export function setupDetails(data: { secret?: string; otpauth_uri?: string }) {
  if (!data?.secret) throw new Error('Missing authenticator setup');
  return { secret: data.secret, uri: data.otpauth_uri };
}

export function recoveryCodes(data: { backup_codes?: string[] }) {
  const codes = data?.backup_codes;
  if (!Array.isArray(codes) || !codes.length || codes.some(code => typeof code !== 'string' || !code.trim())) {
    throw new Error('Missing recovery codes');
  }
  return codes;
}
