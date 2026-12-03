#!/usr/bin/env node
// Turns the backend's ../openapi.yaml (generated from the protos by gnostic)
// into ./openapi.json, the input of `pnpm gen:client`. Run through
// `pnpm gen:client`; the output is committed.
//
// gnostic's document needs a few adjustments for a good TypeScript client:
//
// - operationId `AuthService_GetMe` → `GetMe`, so the generated functions are
//   `getMe`, `getMeOptions`, `loginMutation`, ... (RPC names are unique
//   across services; a clash fails here).
// - schema `iam.v1.AdminUser` → `AdminUser`, so types read `AdminUser`, not
//   `IamV1AdminUser` (a clash fails here too).
// - google.protobuf.ListValue is a JSON array on the wire (protojson), but
//   gnostic describes the message shape. The API uses it only for "string
//   list or absent" fields, so it becomes an array of strings.
// - Timestamps whose proto comment says "Null when ..." are nullable:
//   protojson writes an unset message field as null.
// - Every property of a response object is present (protojson emits
//   unpopulated fields), so they are marked required.

import { readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { parse } from 'yaml'

const here = path.dirname(fileURLToPath(import.meta.url))
const source = path.resolve(here, '../../openapi.yaml')
const target = path.resolve(here, '../openapi.json')

// Routes that also accept a multipart/form-data file upload alongside their
// JSON body (Swagger UI lets callers switch between the two media types).
const MULTIPART_ALTERNATIVES = {
  '/v0/files': {
    fileDescription:
      'File bytes to store inline (at most 32 MiB; returns status "ready" immediately). Omit this media type and send JSON {"file_url": "..."} or {} instead for a link download or presigned upload_url.',
  },
}

// Query parameters that protoc-gen-openapi emits without `required: true` even
// when marked REQUIRED in the proto.
const REQUIRED_QUERY_PARAMS = {
  'get /v0/voices/phrase': new Set(['voice_recording_id']),
}

const doc = parse(readFileSync(source, 'utf8'))

// Schema names.
const renames = new Map()
const taken = new Map()
for (const name of Object.keys(doc.components?.schemas ?? {})) {
  const short = name.split('.').at(-1)
  if (taken.has(short)) {
    throw new Error(`schema name clash: ${taken.get(short)} and ${name}`)
  }
  taken.set(short, name)
  renames.set(name, short)
}
const schemas = {}
for (const [name, schema] of Object.entries(doc.components.schemas)) {
  schemas[renames.get(name)] = schema
}
schemas.ListValue = { type: 'array', items: { type: 'string' } }
delete schemas.Value
doc.components.schemas = schemas
doc.components.securitySchemes = {
  ...doc.components.securitySchemes,
  BearerAuth: {
    type: 'http',
    scheme: 'bearer',
    bearerFormat: 'sk-suno-...',
  },
}

// Rewrite $refs everywhere.
;(function walk(node) {
  if (Array.isArray(node)) return node.forEach(walk)
  if (!node || typeof node !== 'object') return
  if (typeof node.$ref === 'string') {
    const name = node.$ref.replace('#/components/schemas/', '')
    if (renames.has(name)) node.$ref = `#/components/schemas/${renames.get(name)}`
  }
  Object.values(node).forEach(walk)
})(doc)

// Operation ids, and which schemas are responses.
const responseSchemas = new Set()
const operationIds = new Map()
for (const [route, item] of Object.entries(doc.paths ?? {})) {
  for (const [method, op] of Object.entries(item)) {
    if (!op || typeof op !== 'object' || !op.operationId) continue
    const id = op.operationId.split('_').at(-1)
    if (operationIds.has(id)) {
      throw new Error(`operation id clash: ${operationIds.get(id)} and ${method} ${route}`)
    }
    operationIds.set(id, `${method} ${route}`)
    op.operationId = id
    if (route.startsWith('/v0/')) {
      op.security = [{ BearerAuth: [] }]
    }
    // Routes that accept either JSON or multipart/form-data (POST /v0/files):
    // protoc-gen-openapi emits only application/json for body: "*", so add
    // multipart/form-data alongside it for Swagger UI.
    const multipartAlt = method === 'post' && MULTIPART_ALTERNATIVES[route]
    if (multipartAlt && op.requestBody?.content) {
      op.requestBody = {
        required: false,
        content: {
          ...op.requestBody.content,
          'multipart/form-data': {
            schema: {
              type: 'object',
              required: ['file'],
              properties: {
                file: {
                  type: 'string',
                  format: 'binary',
                  description: multipartAlt.fileDescription,
                },
              },
            },
          },
        },
      }
    }
    const reqQuery = REQUIRED_QUERY_PARAMS[`${method} ${route}`]
    if (reqQuery) {
      for (const param of op.parameters ?? []) {
        if (param.in === 'query' && reqQuery.has(param.name)) {
          param.required = true
        }
      }
    }
    // google.protobuf.Empty bodies (`body: "*"` on an argument-less RPC) are
    // optional on the wire; dropping them lets callers pass nothing.
    // gnostic writes those as a body without a schema.
    const bodyContent = op.requestBody?.content?.['application/json']
    if (bodyContent && !bodyContent.schema) delete op.requestBody
    // `body: "*"` routes reuse the request message, path fields included;
    // the server takes those from the path, so the body leaves them out.
    const bodyRef =
      op.requestBody?.content?.['application/json']?.schema?.$ref
    const pathParams = (op.parameters ?? []).filter((p) => p.in === 'path')
    if (bodyRef && pathParams.length) {
      const body = schemas[bodyRef.replace('#/components/schemas/', '')]
      for (const { name } of pathParams) {
        delete body.properties?.[name]
        body.required = body.required?.filter((r) => r !== name)
        if (body.required?.length === 0) delete body.required
      }
      if (route.startsWith('/v0/') && Object.keys(body.properties ?? {}).length === 0) {
        delete op.requestBody
      }
    }
    const ref =
      op.responses?.['200']?.content?.['application/json']?.schema?.$ref
    // Only /api/ (protojson) emits all zero-valued fields; /v0/ uses native
    // Go JSON with omitempty and nullable fields, so skip forcing all required.
    if (ref && !route.startsWith('/v0/')) {
      responseSchemas.add(ref.replace('#/components/schemas/', ''))
    }
  }
}

// Response objects and the objects they contain: all fields present.
const pending = [...responseSchemas]
const seen = new Set()
while (pending.length) {
  const name = pending.pop()
  if (seen.has(name)) continue
  seen.add(name)
  const schema = schemas[name]
  if (!schema?.properties) continue
  schema.required = Object.keys(schema.properties)
  for (const [prop, value] of Object.entries(schema.properties)) {
    if (value.format === 'date-time' && /\bNull when\b/.test(value.description ?? '')) {
      schema.properties[prop] = {
        ...value,
        type: ['string', 'null'],
      }
    }
    for (const ref of [value.$ref, value.items?.$ref, ...(value.allOf ?? []).map((a) => a.$ref)]) {
      if (ref) pending.push(ref.replace('#/components/schemas/', ''))
    }
  }
}

// String fields whose proto comment starts by listing their values
// (`"active" or "disabled".`, `"a", "b" or "c"; default "a".`) become enums.
const valueList = /^\s*((?:"[a-z0-9_]+", )*"[a-z0-9_]+" or "[a-z0-9_]+")[.;]/
for (const schema of Object.values(schemas)) {
  for (const value of Object.values(schema.properties ?? {})) {
    const match = value.type === 'string' && valueList.exec(value.description ?? '')
    if (match) value.enum = [...match[1].matchAll(/"([a-z0-9_]+)"/g)].map((m) => m[1])
  }
}
for (const item of Object.values(doc.paths ?? {})) {
  for (const op of Object.values(item)) {
    if (!op || typeof op !== 'object') continue
    for (const param of op.parameters ?? []) {
      const match = param.schema?.type === 'string' && valueList.exec(param.description ?? '')
      if (match) param.schema.enum = [...match[1].matchAll(/"([a-z0-9_]+)"/g)].map((m) => m[1])
    }
  }
}

doc.openapi = '3.1.0'
writeFileSync(target, JSON.stringify(doc, null, 2) + '\n')
console.log(`wrote ${path.relative(process.cwd(), target)}`)
