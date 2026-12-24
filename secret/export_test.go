package secret

func RestrictedNameForTest(raw, opaque string) Name {
	return Name{raw: raw, opaque: opaque, restricted: true}
}
