class Mrcode < Formula
  desc "Mr. Code — terminal coding agent with locked blueprint, owner approval, and owner-verified proof"
  homepage "https://github.com/CULTUREYES-stack/mr-code"
  license "PolyForm-Noncommercial-1.0.0"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v0.2.3/mrcode_darwin_arm64.tar.gz"
      sha256 "REPLACE_WITH_ACTUAL_SHA256"
    else
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v0.2.3/mrcode_darwin_amd64.tar.gz"
      sha256 "REPLACE_WITH_ACTUAL_SHA256"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v0.2.3/mrcode_linux_arm64.tar.gz"
      sha256 "REPLACE_WITH_ACTUAL_SHA256"
    else
      url "https://github.com/CULTUREYES-stack/mr-code/releases/download/v0.2.3/mrcode_linux_amd64.tar.gz"
      sha256 "REPLACE_WITH_ACTUAL_SHA256"
    end
  end

  def install
    bin.install "mrcode"
  end

  test do
    assert_match /mrcode \d/, shell_output("#{bin}/mrcode --version")
  end
end
