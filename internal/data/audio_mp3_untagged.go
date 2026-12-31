//go:build !mp3lame

package data

// mp3EncoderCompiled reports that pure-Go LAME MP3 encoding was built in.
// go-mediatoolkit fences its LAME-derived encoder behind the mp3lame build tag;
// a build without it still compiles and decodes MP3, but refuses MP3 encoding.
const mp3EncoderCompiled = false
