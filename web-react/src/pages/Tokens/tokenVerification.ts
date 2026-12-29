export interface VerificationInput {
  method: 'password' | 'totp';
  value: string;
}

export function needsVerification(error: unknown) {
  const response = (error as { response?: { status?: number; data?: { code?: string } } })?.response;
  return response?.status === 403 && response.data?.code === 'VERIFICATION_REQUIRED';
}

// Scope the proof to this submission. An interrupted create must never be
// retried automatically, since the key may have been issued already.
export async function verifyAndCreate<T>(
  input: VerificationInput,
  verify: (body: { password: string } | { totp_code: string }) => Promise<{ token?: string }>,
  create: (headers: { 'X-Secure-Verify': string }) => Promise<T>,
): Promise<T> {
  const result = await verify(input.method === 'totp'
    ? { totp_code: input.value.trim() }
    : { password: input.value });
  if (typeof result?.token !== 'string' || !result.token.trim()) throw new Error('Missing verification token');
  return create({ 'X-Secure-Verify': result.token });
}
