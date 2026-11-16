import { AxiosError } from 'axios'
import i18n from '@/i18n/config'
import { apiError } from '@/test-utils/api'
import { afterEach, describe, expect, it } from 'vitest'
import {
  apiErrorMessage,
  getApiError,
  hasErrorCode,
  isUnauthorized,
} from './api-error'

describe('getApiError', () => {
  it('extracts the backend error body and status', () => {
    const error = apiError(409, { code: 'email_taken', message: 'Taken' })
    expect(getApiError(error)).toEqual({
      status: 409,
      code: 'email_taken',
      message: 'Taken',
    })
    expect(hasErrorCode(error, 'email_taken')).toBe(true)
  })

  it('returns null for non-API errors', () => {
    expect(getApiError(new Error('boom'))).toBeNull()
    expect(getApiError(apiError(502, '<html>Bad gateway</html>'))).toBeNull()
  })
})

describe('isUnauthorized', () => {
  it('is true only for a 401 with code unauthorized', () => {
    expect(
      isUnauthorized(apiError(401, { code: 'unauthorized', message: '' }))
    ).toBe(true)
    expect(
      isUnauthorized(
        apiError(401, { code: 'invalid_credentials', message: '' })
      )
    ).toBe(false)
    expect(
      isUnauthorized(apiError(403, { code: 'forbidden', message: '' }))
    ).toBe(false)
  })
})

describe('apiErrorMessage', () => {
  afterEach(async () => {
    await i18n.changeLanguage('en')
  })

  it('translates known codes instead of using the server message', async () => {
    const error = apiError(401, {
      code: 'invalid_credentials',
      message: 'Incorrect email or password (server)',
    })
    expect(apiErrorMessage(error)).toBe('Incorrect email or password.')

    await i18n.changeLanguage('zh')
    expect(apiErrorMessage(error)).toBe('邮箱或密码错误。')
  })

  it('uses the first detail message for validation errors', () => {
    const error = apiError(422, {
      code: 'validation_error',
      message: 'Invalid request',
      details: [
        { loc: ['body', 'email'], msg: 'not a valid email', type: 'x' },
        { loc: ['body', 'password'], msg: 'too short', type: 'y' },
      ],
    })
    expect(apiErrorMessage(error)).toBe('not a valid email')
  })

  it('lists missing permissions for forbidden errors', () => {
    const error = apiError(403, {
      code: 'forbidden',
      message: 'Forbidden',
      details: { missing: ['user:create', 'role:read'] },
    })
    expect(apiErrorMessage(error)).toBe(
      "You don't have permission to do that. Missing: user:create, role:read"
    )
  })

  it('falls back to the server message for unknown codes', () => {
    const error = apiError(400, { code: 'brand_new', message: 'Server says' })
    expect(apiErrorMessage(error)).toBe('Server says')
  })

  it('reports network errors and unknown errors generically', () => {
    expect(apiErrorMessage(new AxiosError('Network Error'))).toBe(
      'Network error. Please check your connection.'
    )
    expect(apiErrorMessage(new Error('boom'))).toBe('Something went wrong!')
  })
})
