# typed: false
# frozen_string_literal: true

# Pilot — the HOST of the four-system: the local-model OODA loop (pilot) and the
# zero-LLM living-world page (castle). HEAD builds main; stable stanza at the tag.
class Pilot < Formula
  desc "The HOST of the four-system: a model-agnostic agent loop over the witnessed wire"
  homepage "https://github.com/rrrishi123/pilot"
  license "MIT"
  head "https://github.com/rrrishi123/pilot.git", branch: "main"
  # STABLE — fill at the cut:
  #   url "https://github.com/rrrishi123/pilot/archive/refs/tags/v0.0.5.tar.gz"
  #   sha256 "FILL_AT_CUT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(output: bin/"pilot"), "."
    system "go", "build", *std_go_args(output: bin/"castle"), "./cmd/castle"
  end

  test do
    assert_match "-provider", shell_output("#{bin}/pilot --badflag 2>&1", 2)
    assert_match "-serve", shell_output("#{bin}/castle --badflag 2>&1", 2)
  end
end
