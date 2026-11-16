import { AxiosError, AxiosHeaders } from 'axios'

/** An axios error carrying a backend error body, as the API client throws. */
export function apiError(
  status: number,
  body: { code: string; message?: string; details?: unknown } | unknown
) {
  const data =
    typeof body === 'object' && body !== null && 'code' in body
      ? { message: '', ...body }
      : body
  const error = new AxiosError('Request failed')
  error.response = {
    status,
    statusText: '',
    headers: {},
    config: { headers: new AxiosHeaders() },
    data,
  }
  return error
}
