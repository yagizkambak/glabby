package install

import "gitlab.com/yagizkambak/glabby/internal/model"

// Image returns the docker pull commands for tag t of the image at address
// (from config.Context.ImageAddress, which does not validate). byDigest is ""
// when the tag lists no digest. Any invalid part makes the whole result
// ErrUnsafe. The registry client already reduces a bad digest to "", so
// ErrUnsafe for a digest is defence in depth. IPv6 hosts are refused.
func Image(address string, t model.ImageTag) (byTag, byDigest string, err error) {
	if !validImageAddress(address) || !tagRe.MatchString(t.Name) {
		return "", "", ErrUnsafe
	}
	byTag = "docker pull " + address + ":" + t.Name
	if t.Digest == "" {
		return byTag, "", nil
	}
	if !digestRe.MatchString(t.Digest) {
		return "", "", ErrUnsafe
	}
	return byTag, "docker pull " + address + "@" + t.Digest, nil
}
