//go:build darwin && cgo

package main

/*
#include <sandbox.h>
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static int deny_all(void) {
 char *error = NULL;
 int result = sandbox_init("(version 1)(deny default)", 0, &error);
 if (error) sandbox_free_error(error);
 return result;
}
*/
import "C"

// Darwin rejects hard DATA/AS limits on this host. The supervisor checks
// resident bytes via proc_pid_rusage before handoff and throughout every
// call and kills the child over budget. No JS may run while idle.
func restrictProcess() bool { return C.deny_all() == 0 }
