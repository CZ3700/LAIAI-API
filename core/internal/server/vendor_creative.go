package server

func (v vendorIngress) registerCreative() {
	providers := []string{"suno"}
	v.task("POST", "/suno/submit/:action", "sunoapi", providers, "", v.ts.HandleSunoSubmit)
	v.task("POST", "/suno/fetch", "sunoapi", providers, "", v.ts.HandleSunoBatch)
	v.task("GET", "/suno/fetch/:task_id", "sunoapi", providers, "", v.ts.HandleSunoFetch)
}
