// Package fsutiltest holds test support for code that reads user-chosen files:
// a FIFO to hand to the reader, and a guard that fails the test when the read
// blocks. The helpers exist on Unix only.
package fsutiltest
