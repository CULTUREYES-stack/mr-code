class Mrcode < Formula
  desc "Terminal coding agent that keeps project decisions across models"
  homepage "https://github.com/CULTUREYES-stack/mr-code"
  version "0.1.8"
  license "PolyForm-Noncommercial-1.0.0"

  # Checksums are filled in at release time from checksums.txt. Until this
  # formula is published to a tap, install with the one-line script instead:
  #   curl -fsSL https://raw.githubusercontent.com/CULTUREYES-stack/mr-code/main/scripts/install.sh | sh

  on_macos do
    on_arm do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_darwin_arm64.tar.gz"
      sha256 "FILL_FROM_CHECKSUMS"
    end
    on_intel do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_darwin_amd64.tar.gz"
      sha256 "FILL_FROM_CHECKSUMS"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_linux_arm64.tar.gz"
      sha256 "FILL_FROM_CHECKSUMS"
    end
    on_intel do
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v#{version}/mrcode_linux_amd64.tar.gz"
      sha256 "FILL_FROM_CHECKSUMS"
    end
  end

  def install
    bin.install "mrcode"
  end

  test do
    system "#{bin}/mrcode", "--version"
  end
end
