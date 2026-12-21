class Mrcode < Formula
  desc "Terminal coding agent with locked blueprints, multi-model teams, and mandatory verification gates"
  homepage "https://github.com/CULTUREYES-stack/mr-code"
  version "VERSION"
  license "PolyForm-Noncommercial-1.0.0"

  # scripts/package.sh fills in the version and checksums from the release.

  on_macos do
    on_arm do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_darwin_arm64.tar.gz"
      sha256 "SHA_darwin_arm64"
    end
    on_intel do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_darwin_amd64.tar.gz"
      sha256 "SHA_darwin_amd64"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_linux_arm64.tar.gz"
      sha256 "SHA_linux_arm64"
    end
    on_intel do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_linux_amd64.tar.gz"
      sha256 "SHA_linux_amd64"
    end
  end

  def install
    bin.install "mrcode"
  end

  test do
    system "#{bin}/mrcode", "--version"
    assert_match "nod", shell_output("#{bin}/mrcode nod-daemon --version")
  end
end
