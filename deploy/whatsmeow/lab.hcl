# The codec target is the ordinary runtime from this checkout, never a remote
# production tag. BuildKit passes it directly to the secondary-only build.
target "codec" {
  context = "."
  dockerfile = "Dockerfile"
  platforms = ["linux/arm64"]
}

target "lab" {
  context = "."
  dockerfile = "deploy/whatsmeow/Dockerfile.lab"
  platforms = ["linux/arm64"]
  args = { CODEC_IMAGE = "lab-codec" }
  contexts = { lab-codec = "target:codec" }
  output = ["type=docker", "type=oci,dest=native-lab.tar"]
  tags = ["local/bifrost-native-lab:rehearsal"]
}
