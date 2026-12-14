# typed: false
# frozen_string_literal: true

# HttpMcp — the WIRE of the four-system: the stdio MCP server (http-mcp), the
# one-command dispatcher (eight), the MITM witness (wire) and the BiDi broker
# (channel). Same inward-staged shape as eight-collector.rb: HEAD builds main;
# the stable url+sha256 stanza fills at the tag (Rishi's to mint).
class HttpMcp < Formula
  desc "The WIRE of the four-system: lean HTTP/MCP CALL+CHANNEL atoms, zero provider awareness"
  homepage "https://github.com/rrrishi123/http-mcp"
  license "MIT"
  head "https://github.com/rrrishi123/http-mcp.git", branch: "main"
  # STABLE — fill at the cut:
  #   url "https://github.com/rrrishi123/http-mcp/archive/refs/tags/v0.0.5.tar.gz"
  #   sha256 "FILL_AT_CUT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(output: bin/"http-mcp"), "./cmd/mcp"
    system "go", "build", *std_go_args(output: bin/"eight"), "./cmd/eight"
    system "go", "build", *std_go_args(output: bin/"wire"), "./cmd/wire"
    system "go", "build", *std_go_args(output: bin/"channel"), "./cmd/channel"
  end

  test do
    # the dispatcher prints its atom list on a bad atom; wire has flags
    assert_match "atoms:", shell_output("#{bin}/eight 2>&1", 2)
    assert_match "-listen", shell_output("#{bin}/wire --badflag 2>&1", 2)
  end
end
