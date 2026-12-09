# typed: false
# frozen_string_literal: true

# Adapters — the PROVIDERS of the four-system: the browser seat (Firefox/Chrome
# over BiDi/CDP) and the gitbroker store-and-forward relay. HEAD builds main;
# stable stanza at the tag. (webrtc is a separate module and not packaged here.)
class Adapters < Formula
  desc "The PROVIDERS of the four-system: browser seat + gitbroker relay over the witnessed wire"
  homepage "https://github.com/rrrishi123/adapters"
  license "MIT"
  head "https://github.com/rrrishi123/adapters.git", branch: "main"
  # STABLE — fill at the cut:
  #   url "https://github.com/rrrishi123/adapters/archive/refs/tags/v0.0.5.tar.gz"
  #   sha256 "FILL_AT_CUT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(output: bin/"browser"), "./browser/cmd/browser"
    system "go", "build", *std_go_args(output: bin/"gitbroker"), "./gitbroker/cmd/gitbroker"
  end

  test do
    assert_match "usage: browser", shell_output("#{bin}/browser 2>&1")
    assert_match "-bridge", shell_output("#{bin}/gitbroker --badflag 2>&1", 2)
  end
end
