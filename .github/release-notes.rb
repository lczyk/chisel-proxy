#!/usr/bin/env ruby
# frozen_string_literal: true

# Prints the release notes of a version tag: the subjects of the commits since
# the version tag before it, grouped by their conventional prefix.
#
# usage: release-notes.rb <tag>

require "open3"

# The commit types, in the order of their sections, with the section titles.
TITLES = {
  "feat" => "features",
  "fix" => "fixes",
  "perf" => "performance",
  "refactor" => "refactors",
  "docs" => "docs",
  "test" => "tests",
  "bench" => "benchmarks",
  "ci" => "ci",
  "chore" => "chores",
  "revert" => "reverts",
  "other" => "other"
}.freeze

# "type: text", "type(scope): text", with an optional ! or ? marker.
SUBJECT = /\A(?<type>[a-z]+)(\((?<scope>[^)]+)\))?[!?]?: (?<text>.*)\z/

# The output of a git command, or nil if it failed.
def git(*args)
  out, status = Open3.capture2("git", *args, err: File::NULL)
  out.strip if status.success?
end

abort "usage: release-notes.rb <tag>" unless ARGV.size == 1
tag = ARGV.first
git("rev-parse", "--verify", "--quiet", "refs/tags/#{tag}^{commit}") or abort "release-notes: no tag #{tag}"

# The nearest version tag below this one. A pkg/v* tag never matches: it does
# not start with v.
previous = git("describe", "--tags", "--abbrev=0", "--match", "v[0-9]*.[0-9]*.[0-9]*", "#{tag}^")
range = previous ? "#{previous}..#{tag}" : tag
log = git("log", "--no-merges", "--reverse", "--format=%h %s", range) or abort "release-notes: git log failed"

sections = Hash.new { |hash, type| hash[type] = [] }
log.each_line(chomp: true) do |line|
  commit, subject = line.split(" ", 2)
  parsed = SUBJECT.match(subject)
  next if parsed && parsed[:type] == "release" # the release commit itself

  if parsed && TITLES.key?(parsed[:type]) && parsed[:type] != "other"
    scope = parsed[:scope] ? "**#{parsed[:scope]}**: " : ""
    sections[parsed[:type]] << "- #{scope}#{parsed[:text]} (#{commit})"
  else
    sections["other"] << "- #{subject} (#{commit})"
  end
end

TITLES.each do |type, title|
  puts "## #{title}", "", sections[type], "" if sections.key?(type)
end

repo = ENV.fetch("GITHUB_REPOSITORY", "")
if previous && !repo.empty?
  puts "**full changelog**: https://github.com/#{repo}/compare/#{previous}...#{tag}"
end
