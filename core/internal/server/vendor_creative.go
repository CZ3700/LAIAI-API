package server

func (v vendorIngress) registerCreative() {
	providers := []string{"suno"}
	v.task("POST", "/suno/submit/:action", "sunoapi", providers, "", v.ts.HandleSunoSubmit)
	v.task("POST", "/suno/fetch", "sunoapi", providers, "", v.ts.HandleSunoBatch)
	v.task("GET", "/suno/fetch/:task_id", "sunoapi", providers, "", v.ts.HandleSunoFetch)

	// Retain the mode as part of the persisted operation. Only these literal
	// prefixes have routes. The old, unprefixed wildcard still handles the
	// original six actions when the optional routes are disabled.
	mj := []string{"midjourney"}
	for _, mode := range []string{"", "/fast", "/relax", "/turbo"} {
		root := mode + "/mj/"
		for _, action := range []string{"action", "simple-change", "edits", "video", "upload-discord-images"} {
			v.task("POST", root+"submit/"+action, "midjourney", mj, "", v.ts.HandleMJNativeSubmit)
		}
		v.task("POST", root+"insight-face/swap", "midjourney", mj, "", v.ts.HandleMJNativeSubmit)
		v.task("GET", root+"task/:id/image-seed", "midjourney", mj, "", v.ts.HandleMJSeed)
		if mode == "" {
			continue
		}
		for _, action := range []string{"imagine", "change", "modal", "shorten", "blend", "describe"} {
			v.task("POST", root+"submit/"+action, "midjourney", mj, "", v.ts.HandleMJNativeSubmit)
		}
		v.task("GET", root+"task/:id/fetch", "midjourney", mj, "", v.ts.HandleMJFetch)
		v.task("POST", root+"task/list-by-condition", "midjourney", mj, "", v.ts.HandleMJList)
		v.task("GET", root+"image/:id", "midjourney", mj, "", v.ts.HandleMJImage)
	}
}
