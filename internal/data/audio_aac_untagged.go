//go:build !aacfdk

package data

// aacCompiled reports that AAC decoding was built in. go-mediatoolkit
// fences its AAC engine behind the aacfdk build tag; a build without it
// can still enrol voices, but refuses every M4A, MP4 and ADTS recording.
const aacCompiled = false
